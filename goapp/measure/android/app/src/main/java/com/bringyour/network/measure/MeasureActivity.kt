package com.bringyour.network.measure

import android.app.Activity
import android.app.ActivityManager
import android.content.Intent
import android.os.Build
import android.os.Bundle
import android.os.Handler
import android.os.Looper
import android.os.SystemClock
import android.util.Log
import android.webkit.CookieManager
import android.webkit.WebView
import android.widget.Button
import android.widget.LinearLayout
import android.widget.ScrollView
import android.widget.TextView
import com.bringyour.network.goapp.GoAppEngines
import java.io.File
import java.io.IOException
import java.net.InetAddress
import java.net.ServerSocket
import java.net.Socket
import java.nio.ByteBuffer
import java.nio.ByteOrder
import java.util.concurrent.atomic.AtomicInteger
import kotlin.concurrent.thread
import org.json.JSONArray
import org.json.JSONObject

/**
 * Measures the app's own web engine for Go apps (sidecar DESIGN-COMPUTE.md section 58) in an app of its own, built from the
 * app's files in goapp/. Its button measures everything three times. By adb it does one thing at a time:
 *   am start -n com.example.goapp.measure/com.bringyour.network.measure.MeasureActivity --es cmd <cmd> [--es name <name>] [--ei times <n>]
 *   all            everything, `times` times
 *   build <plan>   assets/plans/<plan>.json: the tool's calls, one after another, in one engine. A file that an earlier call
 *                  made is named <the call's number>:<its path>
 *   run <file>     assets/files/<file>.wasm as a Go app, with ur.echo; stop <file> <millis> ends it after that time
 *   hold <file>    runs it and leaves it running; close ends it
 *   probe <page>   probe or probe-open: a hostile page in the engine's place, and how many connections it made to this app
 * Each thing it measured is one line of JSON, on the screen, in results.txt of its own files and in the log under GOAPP.
 */
class MeasureActivity : Activity() {
    private val handler = Handler(Looper.getMainLooper())
    private lateinit var text: TextView
    private var taps = 0
    private var held: Engine? = null
    private var worstFrameMillis = 0L
    private val results = StringBuilder()

    override fun onCreate(state: Bundle?) {
        super.onCreate(state)
        text = TextView(this).apply { textSize = 11f; setTextIsSelectable(true) }
        val tap = Button(this).apply { this.text = "tap"; setOnClickListener { taps += 1; say("tap", JSONObject().put("taps", taps)) } }
        val all = Button(this).apply { this.text = "Measure everything"; setOnClickListener { isEnabled = false; thread { all(3) } } }
        val share = Button(this).apply { this.text = "Share the results"; setOnClickListener { share() } }
        setContentView(LinearLayout(this).apply {
            orientation = LinearLayout.VERTICAL
            fitsSystemWindows = true
            keepScreenOn = true
            addView(all)
            addView(share)
            addView(tap)
            addView(ScrollView(this@MeasureActivity).apply { addView(text) })
        })
        say("phone", JSONObject().put("model", Build.MODEL).put("android", Build.VERSION.SDK_INT)
            .put("webView", WebView.getCurrentWebViewPackage()?.versionName).put("processors", Runtime.getRuntime().availableProcessors())
            .put("memoryMegabytes", ActivityManager.MemoryInfo().also { getSystemService(ActivityManager::class.java).getMemoryInfo(it) }.totalMem shr 20))
        // how long the app's own main thread ever waited
        val tick = object : Runnable {
            var last = SystemClock.uptimeMillis()
            override fun run() {
                val now = SystemClock.uptimeMillis()
                worstFrameMillis = maxOf(worstFrameMillis, now - last - 16)
                last = now
                handler.postDelayed(this, 16)
            }
        }
        handler.post(tick)
        // something of the app's own that a hostile file could look for
        CookieManager.getInstance().setCookie("https://goapp.invalid", "canary=app-cookie; Max-Age=86400")
        CookieManager.getInstance().flush()
        File(filesDir, "canary.txt").writeText("canary of the app")
        onNewIntent(intent)
    }

    override fun onNewIntent(intent: Intent) {
        super.onNewIntent(intent)
        val name = intent.getStringExtra("name") ?: ""
        val millis = intent.getIntExtra("millis", 1000).toLong()
        worstFrameMillis = 0
        when (intent.getStringExtra("cmd")) {
            "all" -> thread { all(intent.getIntExtra("times", 3)) }
            "build" -> thread { build(name, intent.getIntExtra("times", 1)) }
            "run" -> thread { run(name, null) }
            "stop" -> thread { run(name, millis) }
            "hold" -> thread { run(name, null, hold = true) }
            "close" -> held?.close()
            "probe" -> thread { probe(name) }
        }
    }

    /** Every file and every plan of the assets, [times] times each, and the endless one stopped. */
    private fun all(times: Int) {
        val files = assets.list("files").orEmpty().map { it.removeSuffix(".wasm") } - "endless"
        listOf("probe", "probe-open").forEach(::probe)
        repeat(times) {
            files.forEach { name -> run(name, null) }
            run("endless", 3000)
        }
        for (plan in assets.list("plans").orEmpty().map { it.removeSuffix(".json") }) {
            build(plan, times)
            repeat(times) { run(plan, null) }
        }
        say("all", JSONObject().put("times", times))
    }

    private fun share() {
        startActivity(Intent.createChooser(Intent(Intent.ACTION_SEND).setType("text/plain").putExtra(Intent.EXTRA_TEXT, results.toString()), null))
    }

    private fun asset(path: String) = assets.open(path).use { it.readBytes() }

    private inner class Engine(toolchain: Boolean, page: String = "engine.html") {
        private val begun = SystemClock.elapsedRealtime()
        private val messages = java.util.concurrent.LinkedBlockingQueue<Pair<JSONObject, ByteArray>>()
        val engine = GoAppEngines(this@MeasureActivity).open(asset(page), toolchain, object : GoAppEngines.Listener {
            override fun received(message: ByteArray) {
                val (head, bytes) = decode(message)
                if (head.optString("type") == "ready") {
                    say("ready", JSONObject().put("millis", SystemClock.elapsedRealtime() - begun))
                } else {
                    messages.add(head to bytes)
                }
            }

            override fun ended(reason: String) {
                messages.add(JSONObject().put("type", "gone").put("reason", reason) to ByteArray(0))
            }
        })

        fun send(head: JSONObject, bytes: ByteArray = ByteArray(0)) = engine.send(encode(head, bytes))

        fun next(): Pair<JSONObject, ByteArray> = messages.take()

        fun close() = engine.close()
    }

    private fun probe(page: String) {
        val connections = AtomicInteger()
        ServerSocket(0, 16, InetAddress.getByName("127.0.0.1")).use { server ->
            thread {
                try {
                    while (true) {
                        server.accept().use { connections.incrementAndGet() }
                    }
                } catch (_: IOException) {
                }
            }
            // that it counts at all
            Socket("127.0.0.1", server.localPort).close()
            val engine = Engine(toolchain = false, page = "$page.html")
            engine.send(JSONObject().put("type", "start").put("run", 1).put("args", JSONArray().put(server.localPort.toString())))
            do {
                val (message, bytes) = engine.next()
                val isOutput = message.optString("type") == "output"
                say(if (isOutput) "output" else "ended", message.put("name", page).put("text", String(bytes)))
            } while (isOutput)
            engine.close()
            say("measured", JSONObject().put("cmd", "probe").put("name", page).put("connections", connections.get() - 1))
        }
    }

    private fun build(name: String, times: Int) {
        val plan = JSONObject(String(asset("plans/$name.json")))
        val engine = Engine(toolchain = true)
        repeat(times) { round ->
            val made = HashMap<String, ByteArray>()
            val whole = SystemClock.elapsedRealtime()
            val steps = plan.getJSONArray("steps")
            for (index in 0 until steps.length()) {
                val step = steps.getJSONObject(index)
                val begun = SystemClock.elapsedRealtime()
                val files = JSONArray()
                val content = java.io.ByteArrayOutputStream()
                val given = step.getJSONArray("files")
                for (at in 0 until given.length()) {
                    val file = given.getJSONObject(at)
                    val bytes = when {
                        file.has("text") -> file.getString("text").toByteArray()
                        file.has("made") -> made.getValue(file.getString("made"))
                        else -> null
                    }
                    files.put(JSONObject().put("path", file.getString("path")).apply { if (bytes == null) put("name", file.getString("name")) else put("byteCount", bytes.size) })
                    bytes?.let(content::write)
                }
                val head = JSONObject().put("type", "tool").put("run", index + 1).put("module", plan.getString("module"))
                    .put("args", step.getJSONArray("args")).put("environment", plan.getJSONArray("environment"))
                    .put("files", files).put("outputs", step.getJSONArray("outputs"))
                engine.send(head, content.toByteArray())
                while (true) {
                    val (message, bytes) = engine.next()
                    if (message.optString("type") == "output") {
                        say("output", JSONObject().put("text", String(bytes).take(400)))
                        continue
                    }
                    var at = 0
                    val outputs = message.optJSONArray("outputs") ?: JSONArray()
                    for (item in 0 until outputs.length()) {
                        val output = outputs.getJSONObject(item)
                        if (output.has("byteCount")) {
                            made["$index:${output.getString("path")}"] = bytes.copyOfRange(at, at + output.getInt("byteCount"))
                            at += output.getInt("byteCount")
                        }
                    }
                    say("step", message.put("round", round).put("step", step.getString("name")).put("wallMillis", SystemClock.elapsedRealtime() - begun))
                    if (message.optString("type") == "gone" || message.optString("reason") != "exited" || message.optInt("code") != 0) {
                        engine.close()
                        say("measured", JSONObject().put("cmd", "build"))
                        return
                    }
                    break
                }
            }
            val result = made[plan.getString("result")]
            say("built", JSONObject().put("name", name).put("round", round).put("wallMillis", SystemClock.elapsedRealtime() - whole)
                .put("byteCount", result?.size ?: -1).put("sha256", result?.let(::hash)).put("worstFrameMillis", worstFrameMillis))
            result?.let { File(filesDir, "$name-built.wasm").writeBytes(it) }
        }
        engine.close()
        say("measured", JSONObject().put("cmd", "build"))
    }

    private fun hash(bytes: ByteArray) = java.security.MessageDigest.getInstance("SHA-256").digest(bytes).joinToString("") { "%02x".format(it) }

    private fun run(name: String, stopAfterMillis: Long?, hold: Boolean = false) {
        val built = File(filesDir, "$name-built.wasm")
        val file = if (built.exists()) built.readBytes() else asset("files/$name.wasm")
        val engine = Engine(toolchain = false)
        val begun = SystemClock.elapsedRealtime()
        engine.send(JSONObject().put("type", "start").put("run", 1).put("args", JSONArray().put(name))
            .put("areas", JSONArray().put(JSONArray().put("ur.echo").put(JSONArray().put("echo")))), file)
        var stopped = 0L
        while (true) {
            val (message, bytes) = engine.next()
            when (message.optString("type")) {
                "started" -> {
                    say("started", message.put("wallMillis", SystemClock.elapsedRealtime() - begun))
                    if (stopAfterMillis != null) {
                        handler.postDelayed({
                            stopped = SystemClock.elapsedRealtime()
                            engine.send(JSONObject().put("type", "stop"))
                        }, stopAfterMillis)
                    }
                    if (hold) {
                        held = engine
                    }
                }
                "output" -> say("output", JSONObject().put("stream", message.getInt("stream")).put("text", String(bytes).take(3000)))
                "call" -> engine.send(JSONObject().put("type", "answer").put("run", 1).put("id", message.getLong("id")).put("code", 0), bytes)
                else -> {
                    if (stopped != 0L) {
                        message.put("stopMillis", SystemClock.elapsedRealtime() - stopped)
                    }
                    say("ended", message.put("wallMillis", SystemClock.elapsedRealtime() - begun).put("worstFrameMillis", worstFrameMillis))
                    break
                }
            }
        }
        engine.close()
        say("measured", JSONObject().put("cmd", "run"))
    }

    private fun say(what: String, value: JSONObject) {
        val line = value.put("what", what).toString()
        Log.i("GOAPP", line)
        synchronized(results) {
            results.append(line).append('\n')
            File(filesDir, "results.txt").writeText(results.toString())
        }
        handler.post { text.append(line + "\n") }
    }

    private fun decode(message: ByteArray): Pair<JSONObject, ByteArray> {
        val count = ByteBuffer.wrap(message).order(ByteOrder.LITTLE_ENDIAN).int
        return JSONObject(String(message, 4, count)) to message.copyOfRange(4 + count, message.size)
    }

    private fun encode(head: JSONObject, bytes: ByteArray): ByteArray {
        val headBytes = head.toString().toByteArray()
        return ByteBuffer.allocate(4 + headBytes.size + bytes.size).order(ByteOrder.LITTLE_ENDIAN).putInt(headBytes.size).put(headBytes).put(bytes).array()
    }
}
