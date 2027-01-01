package ai.cloudfield.android

import android.app.Activity
import android.content.ActivityNotFoundException
import android.content.Intent
import android.net.Uri
import android.view.View
import android.widget.Button
import android.widget.TextView

/**
 * The button that updates this app, in the banner, the gate and the
 * connection screen: it opens Google Play for a Play install and installs
 * the release itself for any other. Every one of them shows the same
 * install's progress, and its failure in [error].
 */
class UpdateButton(private val activity: Activity, private val button: Button, private val error: TextView) {
    private var source = InstallSource.PLAY
    private var tag = ""
    private val listener = { render() }

    init {
        button.setOnClickListener { press() }
        AppUpdate.listeners += listener
    }

    fun offer(source: InstallSource, tag: String) {
        this.source = source
        this.tag = tag
        render()
    }

    fun destroy() {
        AppUpdate.listeners -= listener
    }

    private fun press() {
        if (source == InstallSource.PLAY) {
            openUpdate(activity, updateTargets(source, activity.packageName, tag).orEmpty(), error)
            return
        }
        val state = AppUpdate.state
        if (state is UpdateState.Confirm && state.tag == tag) {
            activity.startActivity(state.dialog)
        } else {
            AppUpdate.install(activity, tag)
        }
    }

    private fun render() {
        if (source == InstallSource.PLAY) {
            button.setText(R.string.update_open_play)
            return
        }
        val state = AppUpdate.state
        button.isEnabled = !AppUpdate.busy
        button.text =
            when (state) {
                is UpdateState.Downloading ->
                    state.percent?.let { activity.getString(R.string.update_downloading_percent, it) }
                        ?: activity.getString(R.string.update_downloading)
                UpdateState.Installing -> activity.getString(R.string.update_installing)
                is UpdateState.Confirm -> activity.getString(if (state.tag == tag) R.string.update_confirm else R.string.update_now)
                else -> activity.getString(R.string.update_now)
            }
        if (state is UpdateState.Failed) error.text = activity.getString(R.string.update_failed, state.message)
        error.visibility = if (state is UpdateState.Failed) View.VISIBLE else View.GONE
    }
}

/**
 * Opens the first of [targets] some app on the phone handles. When none
 * does, [error] shows each one's failure verbatim.
 */
fun openUpdate(activity: Activity, targets: List<UpdateTarget>, error: TextView) {
    val failures = mutableListOf<String>()
    for (target in targets) {
        val intent =
            Intent(Intent.ACTION_VIEW, Uri.parse(target.url)).addCategory(Intent.CATEGORY_BROWSABLE)
        target.packageName?.let(intent::setPackage)
        try {
            activity.startActivity(intent)
            error.visibility = View.GONE
            return
        } catch (e: ActivityNotFoundException) {
            failures += "${target.url}: ${e.message}"
        } catch (e: SecurityException) {
            failures += "${target.url}: ${e.message}"
        }
    }
    error.text = failures.joinToString("\n")
    error.visibility = View.VISIBLE
}
