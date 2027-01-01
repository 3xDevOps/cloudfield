package ai.cloudfield.android

import android.content.Context

private const val PREFS = "cloudfield"
private const val DASHBOARD_URL = "dashboard_url"
private const val MODE = "connection_mode"
private const val GATEWAY_PORT = "gateway_port"
private const val UPDATE_CHECKED_AT = "update_checked_at"
private const val UPDATE_NEXT_CHECK_AT = "update_next_check_at"
private const val UPDATE_ERROR = "update_error"
private const val UPDATE_FAILURE_DISMISSED_AT = "update_failure_dismissed_at"
private const val UPDATE_ANSWERED_AT = "update_answered_at"
private const val UPDATE_CHECK = "update_check"
private const val UPDATE_BEHIND_SINCE = "update_behind_since"
private const val UPDATE_DISMISSED = "update_dismissed"
private const val UPDATE_VIA = "update_via"
private const val UPDATE_AUTO = "update_auto"
private const val UPDATE_TRIED = "update_tried"
private const val PUSH_ENDPOINT = "push_endpoint"
private const val PUSH_P256DH = "push_p256dh"
private const val PUSH_AUTH = "push_auth"
private const val PUSH_SYNCED = "push_synced"
private const val PUSH_ERROR = "push_error"
private const val PUSH_SERVER = "push_server"
private const val PUSH_PERMISSION_ASKED = "push_permission_asked"

/** How the shell reaches a server. */
enum class ConnectionMode(val stored: String) {
    /** Through Cloudfield Edge: the bundled CLI serves the dashboard on loopback. */
    EDGE("edge"),

    /** Straight to the server's HTTPS dashboard on the phone's tailnet. */
    TAILSCALE("tailscale"),
}

fun resolveMode(mode: String?): ConnectionMode? =
    ConnectionMode.entries.firstOrNull { it.stored == mode }

/**
 * The only state the shell itself keeps. It stores no credential: in
 * Tailscale mode the phone's tailnet login is the identity
 * (docs/security.md), and in Edge mode the CLI sidecar keeps the device key
 * and tokens in app-private storage, out of this file.
 */
fun Context.connectionMode(): ConnectionMode? =
    resolveMode(prefs().getString(MODE, null))

fun Context.storeConnectionMode(mode: ConnectionMode) {
    prefs().edit().putString(MODE, mode.stored).apply()
}

fun Context.storedDashboardUrl(): String? = prefs().getString(DASHBOARD_URL, null)

/** Stores the address and switches to Tailscale mode in one write. */
fun Context.storeDashboardUrl(url: String) {
    prefs()
        .edit()
        .putString(DASHBOARD_URL, url)
        .putString(MODE, ConnectionMode.TAILSCALE.stored)
        .apply()
}

/**
 * The loopback port the Edge gateway asks for, picked once. The dashboard
 * keeps its settings in storage tied to its origin, port included, so a new
 * port on every start would forget them.
 */
fun Context.gatewayPort(): Int {
    val stored = prefs().getInt(GATEWAY_PORT, 0)
    if (stored != 0) return stored
    val port = (20000..59999).random()
    prefs().edit().putInt(GATEWAY_PORT, port).apply()
    return port
}

fun Context.storedUpdate(): StoredUpdate {
    val prefs = prefs()
    return StoredUpdate(
        checkedAt = prefs.getLong(UPDATE_CHECKED_AT, 0),
        nextCheckAt = prefs.getLong(UPDATE_NEXT_CHECK_AT, 0),
        answeredAt = prefs.getLong(UPDATE_ANSWERED_AT, 0),
        line = prefs.getString(UPDATE_CHECK, null),
        error = prefs.getString(UPDATE_ERROR, null),
        behindSince = prefs.getLong(UPDATE_BEHIND_SINCE, 0),
        dismissed = prefs.getString(UPDATE_DISMISSED, null),
        failureDismissedAt = prefs.getLong(UPDATE_FAILURE_DISMISSED_AT, 0),
        via = prefs.getString(UPDATE_VIA, null) ?: VIA_CLI,
    )
}

fun Context.storeUpdate(update: StoredUpdate) {
    prefs()
        .edit()
        .putLong(UPDATE_CHECKED_AT, update.checkedAt)
        .putLong(UPDATE_NEXT_CHECK_AT, update.nextCheckAt)
        .putLong(UPDATE_ANSWERED_AT, update.answeredAt)
        .putString(UPDATE_CHECK, update.line)
        .putString(UPDATE_ERROR, update.error)
        .putLong(UPDATE_BEHIND_SINCE, update.behindSince)
        .putString(UPDATE_DISMISSED, update.dismissed)
        .putLong(UPDATE_FAILURE_DISMISSED_AT, update.failureDismissedAt)
        .putString(UPDATE_VIA, update.via)
        .apply()
}

/** Whether offered releases install while the phone is idle. */
fun Context.autoUpdate(): Boolean = prefs().getBoolean(UPDATE_AUTO, true)

fun Context.storeAutoUpdate(enabled: Boolean) {
    prefs().edit().putBoolean(UPDATE_AUTO, enabled).apply()
}

/** The last release an idle install handed to Android, so a refused one is not downloaded every night. */
fun Context.triedUpdate(): String? = prefs().getString(UPDATE_TRIED, null)

// Written before the install ends this process.
fun Context.storeTriedUpdate(tag: String) {
    prefs().edit().putString(UPDATE_TRIED, tag).commit()
}

/**
 * This phone's UnifiedPush registration: the distributor's endpoint and the
 * Web Push public keys the server encrypts to, which are not secret (the
 * private key stays in the connector's own store). [synced] is whether
 * [server], the connection from [pushServer], has them; [error] is why the
 * last attempt failed, in its own words.
 */
data class StoredPush(
    val endpoint: String?,
    val p256dh: String?,
    val auth: String?,
    val synced: Boolean,
    val error: String?,
    val server: String? = null,
)

fun Context.storedPush(): StoredPush {
    val prefs = prefs()
    return StoredPush(
        endpoint = prefs.getString(PUSH_ENDPOINT, null),
        p256dh = prefs.getString(PUSH_P256DH, null),
        auth = prefs.getString(PUSH_AUTH, null),
        synced = prefs.getBoolean(PUSH_SYNCED, false),
        error = prefs.getString(PUSH_ERROR, null),
        server = prefs.getString(PUSH_SERVER, null),
    )
}

fun Context.storePush(push: StoredPush) {
    prefs()
        .edit()
        .putString(PUSH_ENDPOINT, push.endpoint)
        .putString(PUSH_P256DH, push.p256dh)
        .putString(PUSH_AUTH, push.auth)
        .putBoolean(PUSH_SYNCED, push.synced)
        .putString(PUSH_ERROR, push.error)
        .putString(PUSH_SERVER, push.server)
        .commit()
}

/**
 * The connection a push registration was handed to: the tailnet dashboard's
 * address, or Cloudfield Edge. Choosing another under Connection subscribes again.
 */
fun Context.pushServer(): String? =
    when (connectionMode()) {
        ConnectionMode.TAILSCALE -> storedDashboardUrl()
        ConnectionMode.EDGE -> "edge"
        null -> null
    }

/** Whether Android's notification permission dialog was ever launched. */
fun Context.pushPermissionAsked(): Boolean = prefs().getBoolean(PUSH_PERMISSION_ASKED, false)

fun Context.markPushPermissionAsked() {
    prefs().edit().putBoolean(PUSH_PERMISSION_ASKED, true).commit()
}

private fun Context.prefs() = getSharedPreferences(PREFS, Context.MODE_PRIVATE)
