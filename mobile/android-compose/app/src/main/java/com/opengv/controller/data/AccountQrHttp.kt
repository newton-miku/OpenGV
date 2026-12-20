package com.opengv.controller.account

import android.util.JsonReader
import android.util.JsonToken
import java.io.StringReader
import java.net.URL
import java.nio.ByteBuffer
import javax.net.ssl.HttpsURLConnection
import org.json.JSONObject

private const val QR_RESPONSE_LIMIT = 8192

// Only called with the canonical origin already confirmed during account login.
// Never copy a server response, URL or exception message into logs or user-visible errors.
internal fun postQrLogin(origin: String, bearer: String, action: QrAction, id: String, review: String?): QrReply {
    check(accountOrigin(origin) == origin && (action == QrAction.INSPECT) == (review == null))
    val body = JSONObject().put("requestId", id)
    if (review != null) body.put("reviewToken", review)
    val bytes = body.toString().toByteArray(Charsets.UTF_8)
    val connection = URL("$origin/v1/qr-login/${action.path}").openConnection() as HttpsURLConnection
    try {
        connection.apply {
            instanceFollowRedirects = false
            useCaches = false
            connectTimeout = 6000
            readTimeout = 6000
            requestMethod = "POST"
            doOutput = true
            setFixedLengthStreamingMode(bytes.size)
            setRequestProperty("Authorization", "Bearer $bearer")
            setRequestProperty("Content-Type", "application/json")
            setRequestProperty("Accept", "application/json")
            setRequestProperty("Accept-Encoding", "identity")
            setRequestProperty("Cache-Control", "no-store")
        }
        connection.outputStream.use { it.write(bytes) }
        val status = connection.responseCode
        if (action == QrAction.REJECT) {
            if (status != 204) throw qrHttpFailure(status)
            return QrReply(emptyMap(), 0)
        }
        if (status != 200) throw qrHttpFailure(status)
        val serverMillis = connection.date.takeIf { it > 0 } ?: System.currentTimeMillis()
        check(connection.contentType?.substringBefore(';')?.trim().equals("application/json", ignoreCase = true))
        check(connection.contentEncoding == null || connection.contentEncoding.equals("identity", ignoreCase = true))
        check(connection.contentLengthLong <= QR_RESPONSE_LIMIT)
        val raw = ByteArray(QR_RESPONSE_LIMIT + 1)
        var count = 0
        connection.inputStream.use { input ->
            while (true) {
                val n = input.read(raw, count, raw.size - count)
                if (n < 0) break
                count += n
                check(n > 0 && count <= QR_RESPONSE_LIMIT)
            }
        }
        val text = Charsets.UTF_8.newDecoder().decode(ByteBuffer.wrap(raw, 0, count)).toString()
        val fields = mutableMapOf<String, String>()
        JsonReader(StringReader(text)).use { json ->
            json.isLenient = false
            json.beginObject()
            while (json.hasNext()) {
                val key = json.nextName()
                check(fields.size < 3 && key !in fields && json.peek() == JsonToken.STRING)
                fields[key] = json.nextString()
            }
            json.endObject()
            check(json.peek() == JsonToken.END_DOCUMENT)
        }
        return QrReply(fields, serverMillis)
    } finally {
        connection.disconnect()
    }
}
