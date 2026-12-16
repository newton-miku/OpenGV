package com.opengv.controller

import com.opengv.controller.session.SyntheticSource
import java.io.Closeable
import java.io.DataInputStream
import java.net.DatagramPacket
import java.net.DatagramSocket
import java.net.InetAddress
import java.net.ServerSocket
import java.nio.ByteBuffer
import java.nio.ByteOrder
import java.security.SecureRandom
import java.util.concurrent.CountDownLatch
import kotlin.concurrent.thread

/** Test-only peer. No external routes, real host, saved device or control grant. */
internal class LoopbackStream(private val clipboardOnly: Boolean = false) : Closeable {
    private val local = InetAddress.getByName("127.0.0.1")
    private val listener = ServerSocket(0, 1, local)
    private val stop = CountDownLatch(1)
    val address = "127.0.0.1:${listener.localPort}"
    val code = (100000 + SecureRandom().nextInt(900000)).toString()
    @Volatile var game = ""
    val sequence = java.util.concurrent.CopyOnWriteArrayList<String>()
    val events = java.util.concurrent.CopyOnWriteArrayList<List<Int>>()
    @Volatile var reportRates = true
    @Volatile var skipNext = false
    @Volatile var error: Throwable? = null
        private set
    @Volatile var clipboard: ClipboardChannel? = null
        private set

    private val worker = thread(name = "OpenGV-test-peer", isDaemon = true) {
        try {
            listener.soTimeout = 15000
            listener.accept().use { socket ->
                socket.soTimeout = 5000
                val input = DataInputStream(socket.getInputStream())
                val output = socket.getOutputStream()
                fun read() = Integer.reverseBytes(input.readInt())
                fun blob() = ByteArray(read().also { check(it in 0..8192) }).also { input.readFully(it) }
                fun send(vararg words: Int) {
                    val bytes = ByteBuffer.allocate(words.size * 4).order(ByteOrder.LITTLE_ENDIAN)
                    for (word in words) bytes.putInt(word)
                    output.write(bytes.array())
                }
                fun text(type: Int, value: String) {
                    val data = value.toByteArray()
                    send(type, data.size)
                    output.write(data)
                }

                check(read() == 1)
                read()
                send(20, 2)
                check(read() == 21 && blob().decodeToString() == code)
                send(20, 0)
                check(read() == 31)
                val identity = org.json.JSONObject(blob().decodeToString())
                check(identity.getBoolean("mediaBindingV1") && identity.getBoolean("smartMouseV1") && identity.getBoolean("gameLayoutV1"))
                if (clipboardOnly) check(identity.getBoolean("clipboardTextOnly"))
                val width = if (clipboardOnly) ClipboardChannel.WIDTH else SyntheticSource.WIDTH
                val height = if (clipboardOnly) ClipboardChannel.HEIGHT else SyntheticSource.HEIGHT
                text(30, "Loopback")
                send(8, 1, 0, 0, 0, width, height, 0, 1)
                output.write(ByteArray(32))
                check(read() == 9 && read() == 0)
                DatagramSocket(0, local).use { video ->
                    DatagramSocket(0, local).use { audio ->
                        send(2, video.localPort, audio.localPort, width, height, 30, 4000)
                        val binding = ByteArray(32).also { SecureRandom().nextBytes(it) }
                        send(37)
                        output.write(binding)
                        send(7, 0)
                        val registration = DatagramPacket(ByteArray(64), 64)
                        video.soTimeout = 5000
                        video.receive(registration)
                        check(registration.address == local && registration.length == 33)
                        check(registration.data[0] == 86.toByte() && binding.contentEquals(registration.data.copyOfRange(1, 33)))
                        var frame = 0
                        val sendFrame: (ByteArray) -> Unit = { au ->
                            runCatching {
                                if (skipNext) {
                                    frame++
                                    skipNext = false
                                    return@runCatching
                                }
                                val count = (au.size + 1099) / 1100
                                for (i in 0 until count) {
                                    val size = minOf(1100, au.size - i * 1100)
                                    val bytes = ByteBuffer.allocate(10 + size).order(ByteOrder.LITTLE_ENDIAN)
                                    for (word in intArrayOf(0x564f, frame, i, count, size)) bytes.putShort(word.toShort())
                                    bytes.put(au, i * 1100, size)
                                    video.send(DatagramPacket(bytes.array(), bytes.capacity(), registration.socketAddress))
                                }
                                frame++
                            }.onFailure { error = it }
                        }
                        if (clipboardOnly) {
                            // Hand off both control directions before sending the single scripted AU.
                            // No competing reader, periodic reports, encoder or Activity in this mode.
                            clipboard = ClipboardChannel(::text, ::read, ::blob) { check(input.read() == -1) }
                            sendFrame(ClipboardChannel.accessUnit)
                            check(stop.await(15, java.util.concurrent.TimeUnit.SECONDS))
                            return@thread
                        }
                        val source = SyntheticSource(sendFrame)
                        try {
                            source.start()
                            while (stop.count > 0) {
                                if (reportRates) {
                                    val tag = game
                                    val slot = if (tag.isEmpty()) 0 else 1
                                    text(32, """{"textInputV1":true,"videoRatesV1":true,"captureFPS10":299,"encodeFPS10":287,"smartMouseV1":true,"relativeDisplay":$slot,"gameTag":"$tag"}""")
                                }
                                while (input.available() >= 4) {
                                    when (val kind = read()) {
                                        4 -> {
                                            val event = List(5) { read() }
                                            events += event
                                            if (event[0] == 5) sequence += "key:${event[1]}:${event[3]}"
                                        }
                                        59 -> sequence += blob().decodeToString()
                                        5 -> send(6)
                                        28 -> Unit
                                        else -> error("Unexpected control $kind")
                                    }
                                }
                                stop.await(500, java.util.concurrent.TimeUnit.MILLISECONDS)
                            }
                        } finally {
                            source.stop()
                        }
                    }
                }
            }
        } catch (failure: Throwable) {
            if (stop.count > 0) error = failure
        }
    }

    override fun close() {
        stop.countDown()
        listener.close()
        worker.join(6500)
        check(!worker.isAlive)
    }
}
