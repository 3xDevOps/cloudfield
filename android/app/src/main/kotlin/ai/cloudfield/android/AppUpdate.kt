package ai.cloudfield.android

import android.app.PendingIntent
import android.app.job.JobInfo
import android.app.job.JobParameters
import android.app.job.JobScheduler
import android.app.job.JobService
import android.content.BroadcastReceiver
import android.content.ComponentName
import android.content.Context
import android.content.Intent
import android.content.pm.PackageInstaller
import android.net.Network
import android.os.Build
import android.os.Handler
import android.os.Looper
import android.util.Log
import androidx.core.content.IntentCompat
import java.io.IOException
import java.net.HttpURLConnection
import java.net.URL
import java.security.MessageDigest
import java.util.concurrent.atomic.AtomicBoolean

private const val TAG = "cloudfield"
private const val DOWNLOAD_TIMEOUT_MS = 30_000
private const val JOB_ID = 1
private const val NO_SESSION = -1
private const val ACTION_STATUS = "ai.cloudfield.android.UPDATE_STATUS"
private const val EXTRA_RELEASE = "ai.cloudfield.android.RELEASE"
private const val EXTRA_UNATTENDED = "ai.cloudfield.android.UNATTENDED"

/** How far the update this process is installing has got. */
sealed interface UpdateState {
    data object Idle : UpdateState

    /** [percent] is null until the release's signature is checked. */
    data class Downloading(val percent: Int?) : UpdateState

    data object Installing : UpdateState

    /** Android wants the member's yes to [tag]; [dialog] is its own screen for that. */
    data class Confirm(val tag: String, val dialog: Intent) : UpdateState

    data class Failed(val message: String) : UpdateState
}

/**
 * Installs a release APK over this app through Android's package installer,
 * once it matches the release's signed manifest.
 * Android refuses an APK with another package name, another signing key or a
 * lower version, and leaves the running version in place when it does.
 *
 * One install at a time, for the whole process. Main thread only.
 */
object AppUpdate {
    private val main = Handler(Looper.getMainLooper())
    private var cancelled = AtomicBoolean()

    /** The installer session in hand, null until this process starts one. */
    @Volatile
    private var session: Int? = null

    val listeners = mutableSetOf<() -> Unit>()

    var state: UpdateState = UpdateState.Idle
        set(value) {
            field = value
            listeners.toList().forEach { it() }
        }

    /**
     * Asks the open window whether ending the process now would lose nothing
     * typed there. Null while no window is open.
     */
    var askWindow: (((safe: Boolean) -> Unit) -> Unit)? = null

    val busy: Boolean
        get() = state is UpdateState.Downloading || state is UpdateState.Installing

    /**
     * Downloads [tag] and hands it to Android, which ends this process to
     * replace it. An [unattended] install never shows anything: it gives up
     * where Android would ask. [network] carries the download, null for the
     * default one. [done] runs once Android has the APK, or with
     * the failure.
     */
    fun install(context: Context, tag: String, unattended: Boolean = false, network: Network? = null, done: () -> Unit = {}) {
        if (busy) return done()
        val app = context.applicationContext
        val stop = AtomicBoolean().also { cancelled = it }
        // No session has this id, so answers about earlier ones are dropped from here on.
        session = NO_SESSION
        state = UpdateState.Downloading(null)
        Thread {
                val error =
                    try {
                        stage(app, tag, unattended, network, stop)
                        null
                    } catch (e: Exception) {
                        // Besides I/O, the installer throws SecurityException
                        // and IllegalStateException for a session it refuses.
                        Log.w(TAG, "update to $tag failed", e)
                        e.message ?: e.toString()
                    }
                main.post {
                    // The installer's own answer may have come first.
                    if (error != null) state = if (unattended) UpdateState.Idle else UpdateState.Failed(error)
                    done()
                }
            }
            .start()
    }

    /** Whether Android's answer about [id] is for the install in hand, or one an earlier process began. */
    fun owns(id: Int): Boolean = session.let { it == null || it == id }

    /** Stops a download; an APK Android already has still installs. */
    fun cancel() = cancelled.set(true)

    private fun stage(context: Context, tag: String, unattended: Boolean, network: Network?, stop: AtomicBoolean) {
        val url = URL(checkNotNull(releaseApkUrl(tag)) { "not a release tag: $tag" })
        val installer = context.packageManager.packageInstaller
        // What an earlier process left half written keeps its disk space until abandoned.
        for (old in installer.mySessions) installer.abandonSession(old.sessionId)
        val want = signedApk(context, tag)
        val connection = (network?.openConnection(url) ?: url.openConnection()) as HttpURLConnection
        connection.connectTimeout = DOWNLOAD_TIMEOUT_MS
        connection.readTimeout = DOWNLOAD_TIMEOUT_MS
        var created: Int? = null
        try {
            val code = connection.responseCode
            if (code != HttpURLConnection.HTTP_OK) throw IOException("$url answered HTTP $code")
            val params = PackageInstaller.SessionParams(PackageInstaller.SessionParams.MODE_FULL_INSTALL)
            params.setAppPackageName(context.packageName)
            params.setSize(want.size)
            if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.S) {
                params.setRequireUserAction(PackageInstaller.SessionParams.USER_ACTION_NOT_REQUIRED)
            }
            val id = installer.createSession(params)
            created = id
            session = id
            installer.openSession(id).use { open ->
                open.openWrite(RELEASE_APK, 0, want.size).use { out ->
                    connection.inputStream.use { body ->
                        val buffer = ByteArray(64 * 1024)
                        val digest = MessageDigest.getInstance("SHA-256")
                        var written = 0L
                        var shown = -1
                        while (true) {
                            if (stop.get()) throw IOException("the download was stopped")
                            val read = body.read(buffer)
                            if (read < 0) break
                            written += read
                            if (written > want.size) break
                            out.write(buffer, 0, read)
                            digest.update(buffer, 0, read)
                            // Tenths, since a screen reader says each one.
                            val percent = (written * 10 / want.size).toInt() * 10
                            if (percent == shown) continue
                            shown = percent
                            main.post { if (state is UpdateState.Downloading) state = UpdateState.Downloading(percent) }
                        }
                        val got = ApkDigest(digest.digest().joinToString("") { "%02x".format(it) }, written)
                        if (got != want) throw IOException("the download is not the APK the signed $tag release lists: SHA-256 ${got.sha256}, want ${want.sha256}")
                    }
                    open.fsync(out)
                }
                if (unattended) context.storeTriedUpdate(tag)
                main.post { if (state is UpdateState.Downloading) state = UpdateState.Installing }
                open.commit(statusReceiver(context, id, tag, unattended))
            }
        } catch (e: Exception) {
            created?.let { runCatching { installer.abandonSession(it) } }
            throw e
        } finally {
            connection.disconnect()
        }
    }
}

// Mutable because Android adds the outcome to it; explicit, so it reaches
// only this app's own receiver.
private fun statusReceiver(context: Context, session: Int, tag: String, unattended: Boolean) =
    PendingIntent.getBroadcast(
            context,
            session,
            Intent(context, UpdateReceiver::class.java)
                .setAction(ACTION_STATUS)
                .putExtra(EXTRA_RELEASE, tag)
                .putExtra(EXTRA_UNATTENDED, unattended),
            PendingIntent.FLAG_UPDATE_CURRENT or
                if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.S) PendingIntent.FLAG_MUTABLE else 0,
        )
        .intentSender

/**
 * Hears Android's answer to an install, and from the new version that it
 * replaced the old one. Not exported, and declared only in the GitHub build.
 */
class UpdateReceiver : BroadcastReceiver() {
    override fun onReceive(context: Context, intent: Intent) {
        if (intent.action == Intent.ACTION_MY_PACKAGE_REPLACED) {
            showUpdated(context)
            return
        }
        if (intent.action != ACTION_STATUS) return
        val session = intent.getIntExtra(PackageInstaller.EXTRA_SESSION_ID, 0)
        if (!AppUpdate.owns(session)) return
        val unattended = intent.getBooleanExtra(EXTRA_UNATTENDED, false)
        val message = intent.getStringExtra(PackageInstaller.EXTRA_STATUS_MESSAGE)
        when (val status = intent.getIntExtra(PackageInstaller.EXTRA_STATUS, PackageInstaller.STATUS_FAILURE)) {
            PackageInstaller.STATUS_SUCCESS -> AppUpdate.state = UpdateState.Idle
            PackageInstaller.STATUS_PENDING_USER_ACTION -> {
                if (unattended) {
                    runCatching { context.packageManager.packageInstaller.abandonSession(session) }
                    AppUpdate.state = UpdateState.Idle
                    return
                }
                val dialog = IntentCompat.getParcelableExtra(intent, Intent.EXTRA_INTENT, Intent::class.java) ?: return
                dialog.addFlags(Intent.FLAG_ACTIVITY_NEW_TASK)
                // Android ignores the start when Cloudfield is in the
                // background; the button then opens it.
                AppUpdate.state = UpdateState.Confirm(intent.getStringExtra(EXTRA_RELEASE).orEmpty(), dialog)
                context.startActivity(dialog)
            }
            PackageInstaller.STATUS_FAILURE_ABORTED if AppUpdate.state is UpdateState.Confirm -> {
                // The member said no in Android's own dialog.
                AppUpdate.state = UpdateState.Idle
            }
            else -> {
                Log.w(TAG, "update not installed: status $status: $message")
                AppUpdate.state =
                    if (unattended) UpdateState.Idle else UpdateState.Failed(message ?: "Android's installer answered status $status")
            }
        }
    }
}

/**
 * The release to install without asking, or null for none: the one the
 * banner offers, from the check this [mode] trusts, unless an unattended
 * install of it was already [tried]. In Edge mode that is the server's
 * release, never a newer one, which the server could refuse.
 */
fun idleUpdate(
    stored: StoredUpdate,
    source: InstallSource,
    mode: ConnectionMode?,
    enabled: Boolean,
    tried: String?,
    now: Long,
    appUpdatedAt: Long,
): String? {
    if (!enabled || mode == null || source != InstallSource.RELEASE) return null
    return noticeFor(stored, source, now, appUpdatedAt, trustedCheck(mode))?.latest?.takeIf { it != tried }
}

/** The check whose release this app may install: in Edge mode only the server's, through the gateway. */
fun trustedCheck(mode: ConnectionMode?): String = if (mode == ConnectionMode.EDGE) VIA_GATEWAY else VIA_CLI

/** Before Android 12 every install asks, so there is nothing to do unattended. */
fun canInstallUnattended(source: InstallSource): Boolean =
    source == InstallSource.RELEASE && Build.VERSION.SDK_INT >= Build.VERSION_CODES.S

/**
 * Whether idle installs are on. Android asks for every install until the
 * member allows this app to install apps, which the first update does too.
 */
fun installsUnattended(context: Context, source: InstallSource): Boolean =
    canInstallUnattended(source) && context.autoUpdate() && context.packageManager.canRequestPackageInstalls()

/** Installs the offered release once the phone is idle on an unmetered network. */
fun scheduleIdleUpdate(context: Context) {
    val scheduler = context.getSystemService(JobScheduler::class.java)
    // Scheduling again would stop the job if it is running.
    if (scheduler.getPendingJob(JOB_ID) != null) return
    scheduler.schedule(
        JobInfo.Builder(JOB_ID, ComponentName(context, UpdateJob::class.java))
            .setRequiredNetworkType(JobInfo.NETWORK_TYPE_UNMETERED)
            .setRequiresDeviceIdle(true)
            .build(),
    )
}

class UpdateJob : JobService() {
    private val main = Handler(Looper.getMainLooper())
    private var stopped = false
    private var installing = false

    override fun onStartJob(params: JobParameters): Boolean {
        // Android can start the job again on the instance it stopped.
        stopped = false
        installing = false
        Thread {
                val facts = installFacts(applicationContext)
                main.post { if (!stopped) start(params, facts) }
            }
            .start()
        return true
    }

    /** The phone is in use again, or off Wi-Fi: wait for the next idle time. */
    override fun onStopJob(params: JobParameters): Boolean {
        stopped = true
        if (installing) AppUpdate.cancel()
        return true
    }

    private fun start(params: JobParameters, facts: InstallFacts) {
        val tag =
            idleUpdate(
                storedUpdate(),
                facts.source,
                connectionMode(),
                installsUnattended(this, facts.source),
                triedUpdate(),
                System.currentTimeMillis(),
                facts.updatedAt,
            )
        // A dialog the member left open stays theirs to answer.
        if (tag == null || AppUpdate.busy || AppUpdate.state is UpdateState.Confirm) return jobFinished(params, false)
        val install = { safe: Boolean ->
            when {
                stopped -> Unit
                !safe -> jobFinished(params, true)
                else -> {
                    installing = true
                    val network = if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.P) params.network else null
                    AppUpdate.install(this, tag, unattended = true, network = network) { if (!stopped) jobFinished(params, false) }
                }
            }
        }
        AppUpdate.askWindow?.invoke(install) ?: install(true)
    }
}
