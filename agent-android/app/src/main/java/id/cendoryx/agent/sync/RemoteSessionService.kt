package id.cendoryx.agent.sync

import android.annotation.SuppressLint
import android.app.Activity
import android.app.Notification
import android.app.NotificationChannel
import android.app.NotificationManager
import android.app.PendingIntent
import android.app.Service
import android.content.Context
import android.content.Intent
import android.content.pm.ServiceInfo
import android.graphics.Bitmap
import android.graphics.Color
import android.graphics.PixelFormat
import android.hardware.display.DisplayManager
import android.hardware.display.VirtualDisplay
import android.media.ImageReader
import android.media.MediaCodec
import android.media.MediaCodecInfo
import android.media.MediaFormat
import android.media.projection.MediaProjection
import android.media.projection.MediaProjectionManager
import android.os.Build
import android.os.Handler
import android.os.HandlerThread
import android.os.IBinder
import android.provider.Settings
import android.util.Log
import android.view.Gravity
import android.view.WindowManager
import android.widget.Button
import android.widget.LinearLayout
import android.widget.TextView
import id.cendoryx.agent.R
import id.cendoryx.agent.core.RemoteFrame
import id.cendoryx.agent.core.RemoteInput
import id.cendoryx.agent.core.WsClient
import id.cendoryx.agent.store.AgentStore
import id.cendoryx.agent.ui.StatusActivity
import java.io.ByteArrayOutputStream
import java.util.concurrent.ConcurrentHashMap
import java.util.concurrent.CountDownLatch
import java.util.concurrent.TimeUnit
import java.util.concurrent.atomic.AtomicBoolean
import java.util.concurrent.atomic.AtomicInteger
import java.util.concurrent.atomic.AtomicReference
import kotlin.concurrent.thread

/**
 * Foreground MediaProjection service for Task 22 Remote View: encodes H.264 via MediaCodec
 * (automatic fallback to ImageReader JPEG when AVC fails) and streams 14-byte binary frames
 * over mTLS WebSocket while displaying an active banner/notification with Stop.
 */
class RemoteSessionService : Service() {
    private var projection: MediaProjection? = null
    private var virtualDisplay: VirtualDisplay? = null
    private var codec: MediaCodec? = null
    private var imageReader: ImageReader? = null
    private var readerThread: HandlerThread? = null
    private var ws: WsClient? = null
    private var overlayView: LinearLayout? = null
    private var activeSessionId: String? = null
    private val stopping = AtomicBoolean(false)
    private val seq = AtomicInteger(0)

    override fun onBind(intent: Intent?): IBinder? = null

    override fun onStartCommand(intent: Intent?, flags: Int, startId: Int): Int {
        if (intent?.action == ACTION_STOP) {
            stopCleanly("device_stop")
            return START_NOT_STICKY
        }
        val sid = intent?.getStringExtra(EXTRA_SESSION_ID).orEmpty()
        val resultCode = intent?.getIntExtra(EXTRA_RESULT_CODE, Activity.RESULT_CANCELED) ?: Activity.RESULT_CANCELED
        @Suppress("DEPRECATION")
        val dataIntent = intent?.getParcelableExtra<Intent>(EXTRA_RESULT_DATA)
        val maxIdle = intent?.getIntExtra(EXTRA_MAX_IDLE, 300) ?: 300
        if (sid.isBlank() || resultCode != Activity.RESULT_OK || dataIntent == null) {
            if (sid.isNotBlank()) reportStartError(sid, "missing projection grant")
            stopSelf()
            return START_NOT_STICKY
        }

        ensureForeground()
        activeSessionId = sid
        isRunning = true
        notifyUiState(true)
        attachOverlayIfPermitted()

        thread(isDaemon = true, name = "CendoryxRemoteStart") {
            startStreaming(sid, maxIdle, resultCode, dataIntent)
        }
        return START_NOT_STICKY
    }

    private fun startStreaming(sid: String, maxIdle: Int, resultCode: Int, dataIntent: Intent) {
        try {
            val store = AgentStore(this)
            val serverUrl = store.serverUrl() ?: run {
                failAndStop(sid, "server URL not configured")
                return
            }
            val secret = store.state().credential?.secret
            val sslCtx = AgentSync.sslContextFor(store, serverUrl)
            if (serverUrl.startsWith("https://", true) && sslCtx == null) {
                failAndStop(sid, "TLS pins unavailable")
                return
            }
            val wsUrl = serverUrl.trimEnd('/') + "/v1/agent/remote-sessions/$sid/ws"
            val client = WsClient.connect(
                url = wsUrl,
                bearerToken = secret,
                sslSocketFactory = sslCtx?.socketFactory,
                onBinary = { raw ->
                    val decoded = RemoteFrame.decode(raw) ?: return@connect
                    when (decoded.kind) {
                        RemoteFrame.KIND_CONTROL -> {
                            if (String(decoded.payload, Charsets.UTF_8).contains("\"stop\"")) {
                                stopCleanly("remote_control_stop")
                            }
                        }
                        RemoteFrame.KIND_INPUT -> {
                            if (isRunning && !stopping.get()) {
                                val op = RemoteInput.parse(decoded.payload) ?: return@connect
                                Handler(mainLooper).post {
                                    if (isRunning && !stopping.get()) {
                                        RemoteControlAccessibilityService.dispatch(op)
                                    }
                                }
                            }
                        }
                    }
                },
                onClosed = { reason -> stopCleanly("ws_closed:$reason") },
            )
            ws = client

            val mpm = getSystemService(MediaProjectionManager::class.java)
                ?: run { failAndStop(sid, "media projection manager missing"); return }
            val proj = mpm.getMediaProjection(resultCode, dataIntent)
                ?: run { failAndStop(sid, "media projection null"); return }
            projection = proj

            val cbThread = HandlerThread("CendoryxProjCb").apply { start() }
            readerThread = cbThread
            val handler = Handler(cbThread.looper)
            proj.registerCallback(object : MediaProjection.Callback() {
                override fun onStop() {
                    stopCleanly("projection_stopped")
                }
            }, handler)

            val (w, h, dpi) = computeTargetSize()
            if (!startH264Pipeline(proj, client, w, h, dpi)) {
                startJpegFallbackPipeline(proj, client, w, h, dpi, handler)
            }
            reportStartSuccess(sid)
            startIdleWatchdog(maxIdle)
        } catch (e: Exception) {
            Log.w(TAG, "remote stream start failed: " + e.javaClass.simpleName, e)
            failAndStop(sid, "remote start failed: " + (e.message ?: e.javaClass.simpleName))
        }
    }

    private fun startH264Pipeline(
        proj: MediaProjection,
        client: WsClient,
        w: Int,
        h: Int,
        dpi: Int,
    ): Boolean {
        return try {
            val format = MediaFormat.createVideoFormat(MediaFormat.MIMETYPE_VIDEO_AVC, w, h).apply {
                setInteger(MediaFormat.KEY_COLOR_FORMAT, MediaCodecInfo.CodecCapabilities.COLOR_FormatSurface)
                setInteger(MediaFormat.KEY_BIT_RATE, 2_000_000)
                setInteger(MediaFormat.KEY_FRAME_RATE, 24)
                setInteger(MediaFormat.KEY_I_FRAME_INTERVAL, 2)
            }
            val enc = MediaCodec.createEncoderByType(MediaFormat.MIMETYPE_VIDEO_AVC)
            enc.configure(format, null, null, MediaCodec.CONFIGURE_FLAG_ENCODE)
            val surface = enc.createInputSurface()
            enc.start()
            codec = enc
            virtualDisplay = proj.createVirtualDisplay(
                "CendoryxRemoteH264", w, h, dpi,
                DisplayManager.VIRTUAL_DISPLAY_FLAG_AUTO_MIRROR, surface, null, null,
            )
            client.sendBinary(
                RemoteFrame.encodeControl(
                    seq = nextSeq(),
                    tsMs = System.currentTimeMillis(),
                    event = "ready",
                    codec = "h264",
                    width = w,
                    height = h,
                ),
            )
            thread(isDaemon = true, name = "CendoryxH264Drain") {
                drainEncoderLoop(enc, client)
            }
            true
        } catch (e: Exception) {
            Log.w(TAG, "H.264 encoder unavailable, falling back to JPEG: " + e.message)
            runCatching { virtualDisplay?.release() }
            runCatching { codec?.release() }
            virtualDisplay = null
            codec = null
            false
        }
    }

    private fun drainEncoderLoop(enc: MediaCodec, client: WsClient) {
        val info = MediaCodec.BufferInfo()
        try {
            while (!stopping.get()) {
                val idx = enc.dequeueOutputBuffer(info, 25_000)
                if (idx >= 0) {
                    val buf = enc.getOutputBuffer(idx)
                    if (buf != null && info.size > 0) {
                        buf.position(info.offset)
                        buf.limit(info.offset + info.size)
                        val bytes = ByteArray(info.size)
                        buf.get(bytes)
                        val kind = when {
                            (info.flags and MediaCodec.BUFFER_FLAG_CODEC_CONFIG) != 0 -> RemoteFrame.KIND_H264_CONFIG
                            (info.flags and MediaCodec.BUFFER_FLAG_KEY_FRAME) != 0 -> RemoteFrame.KIND_H264_KEY
                            else -> RemoteFrame.KIND_H264_DELTA
                        }
                        client.sendBinary(RemoteFrame.encode(kind, nextSeq(), System.currentTimeMillis(), bytes))
                    }
                    enc.releaseOutputBuffer(idx, false)
                }
            }
        } catch (_: Exception) {
            if (!stopping.get()) stopCleanly("encoder_ended")
        }
    }

    @SuppressLint("WrongConstant")
    private fun startJpegFallbackPipeline(
        proj: MediaProjection,
        client: WsClient,
        w: Int,
        h: Int,
        dpi: Int,
        handler: Handler,
    ) {
        val reader = ImageReader.newInstance(w, h, PixelFormat.RGBA_8888, 2)
        imageReader = reader
        var lastSentMs = 0L
        reader.setOnImageAvailableListener({ ir ->
            val img = ir.acquireLatestImage() ?: return@setOnImageAvailableListener
            try {
                val now = System.currentTimeMillis()
                if (stopping.get() || now - lastSentMs < 90L) return@setOnImageAvailableListener
                val plane = img.planes[0]
                val pixelStride = plane.pixelStride
                val rowStride = plane.rowStride
                val rowPadding = rowStride - pixelStride * w
                val rawBmp = Bitmap.createBitmap(w + rowPadding / pixelStride, h, Bitmap.Config.ARGB_8888)
                rawBmp.copyPixelsFromBuffer(plane.buffer)
                val cropped = if (rowPadding == 0) rawBmp else Bitmap.createBitmap(rawBmp, 0, 0, w, h).also { rawBmp.recycle() }
                val baos = ByteArrayOutputStream()
                cropped.compress(Bitmap.CompressFormat.JPEG, 65, baos)
                cropped.recycle()
                lastSentMs = now
                client.sendBinary(RemoteFrame.encode(RemoteFrame.KIND_JPEG, nextSeq(), now, baos.toByteArray()))
            } catch (_: Exception) {
            } finally {
                img.close()
            }
        }, handler)
        virtualDisplay = proj.createVirtualDisplay(
            "CendoryxRemoteJPEG", w, h, dpi,
            DisplayManager.VIRTUAL_DISPLAY_FLAG_AUTO_MIRROR, reader.surface, null, handler,
        )
        client.sendBinary(
            RemoteFrame.encodeControl(
                seq = nextSeq(),
                tsMs = System.currentTimeMillis(),
                event = "ready",
                codec = "jpeg",
                width = w,
                height = h,
            ),
        )
    }

    private fun startIdleWatchdog(maxIdleSeconds: Int) {
        thread(isDaemon = true, name = "CendoryxRemoteWatchdog") {
            val endAt = System.currentTimeMillis() + maxIdleSeconds * 1000L
            while (!stopping.get()) {
                if (System.currentTimeMillis() >= endAt) {
                    stopCleanly("max_duration")
                    break
                }
                try {
                    Thread.sleep(5_000)
                } catch (_: InterruptedException) {
                    break
                }
            }
        }
    }

    private fun computeTargetSize(): Triple<Int, Int, Int> {
        val dm = resources.displayMetrics
        val srcW = dm.widthPixels.coerceAtLeast(360)
        val srcH = dm.heightPixels.coerceAtLeast(640)
        val scale = if (srcW > 720) 720.0 / srcW else 1.0
        val w = ((srcW * scale).toInt() and 1.inv()).coerceAtLeast(240)
        val h = ((srcH * scale).toInt() and 1.inv()).coerceAtLeast(320)
        return Triple(w, h, dm.densityDpi.coerceAtLeast(160))
    }

    private fun nextSeq(): UInt = seq.incrementAndGet().toUInt()

    private fun ensureForeground() {
        val nm = getSystemService(NotificationManager::class.java)
        if (nm.getNotificationChannel(CHANNEL_ID) == null) {
            nm.createNotificationChannel(
                NotificationChannel(CHANNEL_ID, getString(R.string.remote_channel_name), NotificationManager.IMPORTANCE_LOW),
            )
        }
        val stopIntent = PendingIntent.getService(
            this,
            901,
            Intent(this, RemoteSessionService::class.java).setAction(ACTION_STOP),
            PendingIntent.FLAG_UPDATE_CURRENT or PendingIntent.FLAG_IMMUTABLE,
        )
        val openIntent = PendingIntent.getActivity(
            this,
            902,
            Intent(this, StatusActivity::class.java),
            PendingIntent.FLAG_UPDATE_CURRENT or PendingIntent.FLAG_IMMUTABLE,
        )
        val notif = Notification.Builder(this, CHANNEL_ID)
            .setContentTitle(getString(R.string.remote_active_title))
            .setContentText(getString(R.string.remote_active_text))
            .setSmallIcon(android.R.drawable.presence_video_online)
            .setOngoing(true)
            .setContentIntent(openIntent)
            .addAction(Notification.Action.Builder(null, getString(R.string.remote_stop_btn), stopIntent).build())
            .build()
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.Q) {
            startForeground(NOTIFICATION_ID, notif, ServiceInfo.FOREGROUND_SERVICE_TYPE_MEDIA_PROJECTION)
        } else {
            startForeground(NOTIFICATION_ID, notif)
        }
    }

    @SuppressLint("RtlHardcoded")
    private fun attachOverlayIfPermitted() {
        if (!Settings.canDrawOverlays(this)) return
        Handler(mainLooper).post {
            if (stopping.get() || overlayView != null) return@post
            try {
                val wm = getSystemService(WindowManager::class.java) ?: return@post
                val box = LinearLayout(this).apply {
                    orientation = LinearLayout.HORIZONTAL
                    gravity = Gravity.CENTER_VERTICAL
                    setBackgroundColor(Color.parseColor("#D9B91C1C"))
                    setPadding(24, 12, 16, 12)
                }
                val label = TextView(this).apply {
                    text = getString(R.string.remote_active_title)
                    setTextColor(Color.WHITE)
                    textSize = 13f
                }
                val stopBtn = Button(this).apply {
                    text = getString(R.string.remote_stop_btn)
                    textSize = 12f
                    setOnClickListener { stopCleanly("device_overlay_stop") }
                }
                box.addView(label)
                box.addView(stopBtn)
                val lp = WindowManager.LayoutParams(
                    WindowManager.LayoutParams.WRAP_CONTENT,
                    WindowManager.LayoutParams.WRAP_CONTENT,
                    WindowManager.LayoutParams.TYPE_APPLICATION_OVERLAY,
                    WindowManager.LayoutParams.FLAG_NOT_FOCUSABLE or WindowManager.LayoutParams.FLAG_LAYOUT_IN_SCREEN,
                    PixelFormat.TRANSLUCENT,
                ).apply {
                    gravity = Gravity.TOP or Gravity.END
                    x = 24
                    y = 80
                }
                wm.addView(box, lp)
                overlayView = box
            } catch (e: Exception) {
                Log.w(TAG, "overlay skipped: " + e.message)
            }
        }
    }

    private fun failAndStop(sid: String, reason: String) {
        reportStartError(sid, reason)
        stopCleanly(reason)
    }

    private fun stopCleanly(reason: String) {
        if (!stopping.compareAndSet(false, true)) return
        isRunning = false
        notifyUiState(false)
        runCatching {
            ws?.sendBinary(RemoteFrame.encodeControl(nextSeq(), System.currentTimeMillis(), "stop", reason = reason))
        }
        runCatching { ws?.close() }
        ws = null
        runCatching { virtualDisplay?.release() }
        virtualDisplay = null
        runCatching { codec?.stop(); codec?.release() }
        codec = null
        runCatching { imageReader?.close() }
        imageReader = null
        runCatching { projection?.stop() }
        projection = null
        runCatching { readerThread?.quitSafely() }
        readerThread = null
        overlayView?.let { v ->
            Handler(mainLooper).post {
                runCatching { getSystemService(WindowManager::class.java)?.removeView(v) }
            }
            overlayView = null
        }
        activeSessionId?.let { sid -> reportStartError(sid, "stopped") }
        stopForeground(STOP_FOREGROUND_REMOVE)
        stopSelf()
    }

    override fun onDestroy() {
        stopCleanly("service_destroyed")
        super.onDestroy()
    }

    private fun notifyUiState(active: Boolean) {
        sendBroadcast(
            Intent(ACTION_STATE_CHANGED)
                .setPackage(packageName)
                .putExtra(EXTRA_ACTIVE, active),
        )
    }

    companion object {
        private const val TAG = "CendoryxRemote"
        private const val CHANNEL_ID = "remote_view"
        private const val NOTIFICATION_ID = 42
        private const val EXTRA_SESSION_ID = "session_id"
        private const val EXTRA_MAX_IDLE = "max_idle_seconds"
        private const val EXTRA_RESULT_CODE = "result_code"
        private const val EXTRA_RESULT_DATA = "result_data"
        const val ACTION_STOP = "id.cendoryx.agent.REMOTE_STOP"
        const val ACTION_STATE_CHANGED = "id.cendoryx.agent.REMOTE_STATE_CHANGED"
        const val EXTRA_ACTIVE = "active"

        @Volatile
        var isRunning: Boolean = false
            private set

        private class StartWaiter {
            val latch = CountDownLatch(1)
            val err = AtomicReference<String?>(null)
        }

        private val pendingStarts = ConcurrentHashMap<String, StartWaiter>()

        fun awaitSessionStart(sessionId: String, timeoutSeconds: Long = 45): String? {
            val waiter = pendingStarts.computeIfAbsent(sessionId) { StartWaiter() }
            return try {
                if (!waiter.latch.await(timeoutSeconds, TimeUnit.SECONDS)) {
                    "remote session start timed out"
                } else {
                    waiter.err.get()
                }
            } finally {
                pendingStarts.remove(sessionId)
            }
        }

        fun prepareWaiter(sessionId: String) {
            pendingStarts[sessionId] = StartWaiter()
        }

        fun reportStartSuccess(sessionId: String) {
            pendingStarts[sessionId]?.let {
                it.err.set(null)
                it.latch.countDown()
            }
        }

        fun reportStartError(sessionId: String, reason: String) {
            pendingStarts[sessionId]?.let {
                it.err.compareAndSet(null, reason)
                it.latch.countDown()
            }
        }

        fun startSession(
            context: Context,
            sessionId: String,
            maxIdleSeconds: Int,
            resultCode: Int,
            data: Intent,
        ) {
            val i = Intent(context, RemoteSessionService::class.java)
                .putExtra(EXTRA_SESSION_ID, sessionId)
                .putExtra(EXTRA_MAX_IDLE, maxIdleSeconds)
                .putExtra(EXTRA_RESULT_CODE, resultCode)
                .putExtra(EXTRA_RESULT_DATA, data)
            context.startForegroundService(i)
        }

        fun requestStop(context: Context) {
            context.startService(Intent(context, RemoteSessionService::class.java).setAction(ACTION_STOP))
        }
    }
}
