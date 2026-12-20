package com.opengv.controller.account

import java.net.URI
import javax.net.ssl.HttpsURLConnection

internal fun deviceRemovalUri(origin: String, deviceId: String): URI {
    if (accountOrigin(origin) != origin || !accountDeviceId.matches(deviceId)) {
        throw DirectoryActionFailure(DirectoryActionProblem.STALE)
    }
    return URI("$origin/v1/devices/$deviceId")
}

internal fun checkDeviceRemovalStatus(status: Int) {
    if (status == 204) return
    throw DirectoryActionFailure(when (status) {
        401 -> DirectoryActionProblem.SESSION
        403 -> DirectoryActionProblem.BLOCKED
        404 -> DirectoryActionProblem.STALE
        429 -> DirectoryActionProblem.LIMITED
        else -> DirectoryActionProblem.UNKNOWN
    })
}

// The account service already exposes this action. Keep it in the Android
// client so the gomobile AAR surface and generated binding remain unchanged.
// The bearer stays private to NativeDirectory/QrLoginSession.
internal fun deleteAccountDevice(origin: String, bearer: String, deviceId: String) {
    val uri = deviceRemovalUri(origin, deviceId)
    val connection = try {
        uri.toURL().openConnection() as HttpsURLConnection
    } catch (_: Exception) {
        throw DirectoryActionFailure(DirectoryActionProblem.UNKNOWN)
    }
    try {
        connection.apply {
            instanceFollowRedirects = false
            useCaches = false
            connectTimeout = 6000
            readTimeout = 6000
            requestMethod = "DELETE"
            // Stream an empty request rather than buffer a replayable body.
            doOutput = true
            setFixedLengthStreamingMode(0)
            setRequestProperty("Authorization", "Bearer $bearer")
            setRequestProperty("Accept", "application/json")
            setRequestProperty("Accept-Encoding", "identity")
            setRequestProperty("Cache-Control", "no-store")
        }
        connection.outputStream.close()
        checkDeviceRemovalStatus(connection.responseCode)
    } catch (e: DirectoryActionFailure) {
        throw e
    } catch (_: Exception) {
        // A lost response is never replayed; the user must refresh explicitly.
        throw DirectoryActionFailure(DirectoryActionProblem.UNKNOWN)
    } finally {
        // Cleanup must not change a known response into an ambiguous one.
        try { connection.disconnect() } catch (_: Exception) { }
    }
}
