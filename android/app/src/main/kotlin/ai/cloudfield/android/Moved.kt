package ai.cloudfield.android

import android.app.Activity
import android.content.ActivityNotFoundException
import android.content.Intent
import android.content.pm.PackageManager
import android.net.Uri
import android.os.Handler
import android.os.Looper
import android.provider.Settings
import android.view.View
import android.widget.Button
import android.widget.TextView
import java.util.concurrent.ExecutorService
import java.util.concurrent.Executors

const val OLD_PACKAGE = "ai.cloudfield.android"
const val NEW_PACKAGE = "ai.cloudfield.android"

enum class Move {
    /** This is the app people should use, or the build is not the old one. */
    NONE,

    /** The old app, and the new one is not on the phone yet. */
    DOWNLOAD,

    /** The old app, and the new one is installed: the old one can go. */
    REMOVE,
}

fun moveFor(packageName: String, newInstalled: Boolean): Move =
    when {
        packageName != OLD_PACKAGE -> Move.NONE
        newInstalled -> Move.REMOVE
        else -> Move.DOWNLOAD
    }

/**
 * What the banner shows: [move], unless the person closed it while it showed
 * that same move, or it would offer a download this build has no file for.
 */
fun shownMove(move: Move, dismissed: Move?, hasDownload: Boolean): Move =
    when {
        move == dismissed -> Move.NONE
        move == Move.DOWNLOAD && !hasDownload -> Move.NONE
        else -> move
    }

/**
 * The banner sits at the bottom, where the page scrolls the field being typed
 * in, so it steps aside while the keyboard is open.
 */
fun bannerVisible(shown: Move, keyboardOpen: Boolean): Boolean = shown != Move.NONE && !keyboardOpen

/**
 * The new app's APK on the release this build came from, which carries
 * cloudfield-android.apk beside cloudfield-android.apk. The build drops the tag's
 * leading v from [versionName] (Makefile ANDROID_VERSION_NAME). Null for a
 * build that is not a release.
 */
fun newAppTarget(versionName: String): UpdateTarget? {
    val tag = "v$versionName"
    return if (isReleaseTag(tag)) UpdateTarget("$DOWNLOADS$tag/cloudfield-android.apk") else null
}

/**
 * The banner in the ai.cloudfield.android build that says Cloudfield moved to
 * ai.cloudfield.android. It never touches the update check: that keeps
 * offering this app its own cloudfield-android.apk.
 */
class MovedNotice(private val activity: Activity, private val banner: View) {
    private val main = Handler(Looper.getMainLooper())
    private val executor: ExecutorService = Executors.newSingleThreadExecutor()
    private var versionName = ""
    private var shown = Move.NONE
    private var dismissed: Move? = null
    private var keyboardOpen = false
    private var destroyed = false

    private val detail = banner.findViewById<TextView>(R.id.moved_detail)
    private val error = banner.findViewById<TextView>(R.id.moved_error)
    private val download = banner.findViewById<Button>(R.id.moved_download)
    private val remove = banner.findViewById<Button>(R.id.moved_remove)

    init {
        banner.findViewById<View>(R.id.moved_dismiss).setOnClickListener {
            dismissed = shown
            shown = Move.NONE
            sync()
        }
        download.setOnClickListener {
            openUpdate(activity, listOfNotNull(newAppTarget(versionName)), error)
        }
        remove.setOnClickListener {
            val intent =
                Intent(Settings.ACTION_APPLICATION_DETAILS_SETTINGS, Uri.parse("package:${activity.packageName}"))
            try {
                activity.startActivity(intent)
                error.visibility = View.GONE
            } catch (e: ActivityNotFoundException) {
                error.text = "${intent.data}: ${e.message}"
                error.visibility = View.VISIBLE
            }
        }
    }

    /**
     * Each time the window gains focus: the new app may have been installed
     * while this one was away or, in split screen, beside it.
     */
    fun check() {
        if (activity.packageName != OLD_PACKAGE) return
        val context = activity.applicationContext
        executor.submit {
            val pm = context.packageManager
            val version = pm.getPackageInfo(context.packageName, 0).versionName.orEmpty()
            val installed =
                try {
                    pm.getPackageInfo(NEW_PACKAGE, 0)
                    true
                } catch (_: PackageManager.NameNotFoundException) {
                    false
                }
            main.post {
                if (!destroyed) render(version, installed)
            }
        }
    }

    fun keyboard(open: Boolean) {
        keyboardOpen = open
        sync()
    }

    fun destroy() {
        destroyed = true
        executor.shutdownNow()
    }

    private fun render(version: String, newInstalled: Boolean) {
        versionName = version
        val move = moveFor(activity.packageName, newInstalled)
        shown = shownMove(move, dismissed, newAppTarget(versionName) != null)
        if (shown == Move.NONE) {
            sync()
            return
        }
        val installing = shown == Move.DOWNLOAD
        detail.setText(if (installing) R.string.moved_download_detail else R.string.moved_remove_detail)
        download.visibility = if (installing) View.VISIBLE else View.GONE
        remove.visibility = if (installing) View.GONE else View.VISIBLE
        error.visibility = View.GONE
        sync()
    }

    private fun sync() {
        banner.visibility = if (bannerVisible(shown, keyboardOpen)) View.VISIBLE else View.GONE
    }
}
