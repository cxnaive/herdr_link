package dev.herdr.companion

import android.content.Context
import android.graphics.Color
import android.graphics.SurfaceTexture
import android.media.AudioAttributes
import android.media.MediaPlayer
import android.os.Handler
import android.os.Looper
import android.view.Gravity
import android.view.Surface
import android.view.TextureView
import android.view.View
import android.widget.Button
import android.widget.FrameLayout
import android.widget.LinearLayout
import android.widget.ProgressBar
import android.widget.SeekBar
import android.widget.TextView
import java.util.Locale
import java.util.concurrent.Executors

/**
 * Native streaming video preview using TextureView + MediaPlayer + MediaDataSource.
 * Streams chunks on demand over the authenticated relay without local HTTP servers.
 */
class VideoPreviewView(
    context: Context,
    private val source: VideoStreamSource,
    private val onDownload: (() -> Unit)? = null
) : LinearLayout(context) {
    private val main = Handler(Looper.getMainLooper())
    private val teardown = Executors.newSingleThreadExecutor()
    private var player: MediaPlayer? = null
    private var surface: Surface? = null
    private var prepared = false
    private var muted = false
    private var scrubbing = false
    private var videoWidth = 0
    private var videoHeight = 0
    var isClosed = false
        private set

    private val stage = FrameLayout(context).apply {
        setBackgroundColor(Color.parseColor("#0E1014"))
    }
    private val texture = TextureView(context)
    private val loadingBox = LinearLayout(context).apply {
        orientation = VERTICAL
        gravity = Gravity.CENTER
        setPadding(dp(16), dp(12), dp(16), dp(12))
    }
    private val loadingLabel = TextView(context).apply {
        text = "正在缓冲视频…"
        textSize = 13f
        setTextColor(Color.parseColor("#E6EAF2"))
        gravity = Gravity.CENTER
    }
    private val errorBox = LinearLayout(context).apply {
        orientation = VERTICAL
        gravity = Gravity.CENTER
        setPadding(dp(24), dp(20), dp(24), dp(20))
        visibility = View.GONE
    }
    private val errorLabel = TextView(context).apply {
        textSize = 14f
        setTextColor(Color.parseColor("#FFD7D7"))
        gravity = Gravity.CENTER
        setLineSpacing(0f, 1.25f)
    }

    private val currentTime = TextView(context).apply {
        text = "00:00"
        textSize = 12f
        setTextColor(AgentStyle.muted)
    }
    private val totalTime = TextView(context).apply {
        text = "00:00"
        textSize = 12f
        setTextColor(AgentStyle.muted)
    }
    private val seekBar = SeekBar(context).apply {
        max = 0
        isEnabled = false
        contentDescription = "视频播放进度"
    }
    private val playButton: Button
    private val backButton: Button
    private val forwardButton: Button
    private val muteButton: Button
    private val statusLabel = TextView(context).apply {
        text = "流式播放 · 按需分片加载"
        textSize = 11f
        setTextColor(AgentStyle.muted)
    }

    private val progressTicker = object : Runnable {
        override fun run() {
            if (isClosed) return
            val mp = player
            if (mp != null && prepared && !scrubbing) {
                val pos = runCatching { mp.currentPosition }.getOrDefault(0).coerceAtLeast(0)
                val dur = runCatching { mp.duration }.getOrDefault(0).coerceAtLeast(0)
                if (dur > 0 && seekBar.max != dur) {
                    seekBar.max = dur
                    totalTime.text = formatTime(dur)
                }
                seekBar.progress = pos.coerceIn(0, seekBar.max)
                currentTime.text = formatTime(pos)
                if (runCatching { mp.isPlaying }.getOrDefault(false)) {
                    main.postDelayed(this, 250)
                    return
                }
            }
            updatePlayButton()
        }
    }

    init {
        orientation = VERTICAL
        setBackgroundColor(AgentStyle.background)

        stage.addView(texture, FrameLayout.LayoutParams(-1, -1, Gravity.CENTER))
        loadingBox.addView(ProgressBar(context), LayoutParams(dp(36), dp(36)).apply { bottomMargin = dp(8) })
        loadingBox.addView(loadingLabel)
        stage.addView(loadingBox, FrameLayout.LayoutParams(-2, -2, Gravity.CENTER))

        errorBox.addView(errorLabel)
        val errorActions = LinearLayout(context).apply {
            orientation = HORIZONTAL
            gravity = Gravity.CENTER
        }
        errorActions.addView(
            AgentStyle.button(context, "重试", subtle = true) { startPlayer() }.apply {
                contentDescription = "重新加载视频"
            },
            LayoutParams(-2, dp(44)).apply { topMargin = dp(14); marginEnd = dp(8) }
        )
        if (onDownload != null) {
            errorActions.addView(
                AgentStyle.button(context, "下载原文件", primary = true) { onDownload.invoke() }.apply {
                    contentDescription = "下载视频原文件"
                },
                LayoutParams(-2, dp(44)).apply { topMargin = dp(14) }
            )
        }
        errorBox.addView(errorActions)
        stage.addView(errorBox, FrameLayout.LayoutParams(-1, -2, Gravity.CENTER))
        stage.addOnLayoutChangeListener { _, _, _, _, _, _, _, _, _ -> updateVideoBounds() }
        stage.setOnClickListener { togglePlayback() }
        addView(stage, LayoutParams(-1, 0, 1f))

        val controls = LinearLayout(context).apply {
            orientation = VERTICAL
            setPadding(dp(14), dp(10), dp(14), dp(12))
            background = AgentStyle.shape(context, AgentStyle.panel, 0, AgentStyle.border)
        }

        val seekRow = LinearLayout(context).apply {
            orientation = HORIZONTAL
            gravity = Gravity.CENTER_VERTICAL
        }
        seekRow.addView(currentTime, LayoutParams(-2, -2).apply { marginEnd = dp(8) })
        seekRow.addView(seekBar, LayoutParams(0, -2, 1f))
        seekRow.addView(totalTime, LayoutParams(-2, -2).apply { marginStart = dp(8) })
        controls.addView(seekRow, LayoutParams(-1, -2))

        val buttonRow = LinearLayout(context).apply {
            orientation = HORIZONTAL
            gravity = Gravity.CENTER_VERTICAL
        }
        playButton = AgentStyle.button(context, "播放", primary = true) { togglePlayback() }.apply {
            contentDescription = "播放或暂停视频"
            isEnabled = false
        }
        backButton = AgentStyle.button(context, "-10s", subtle = true) { seekBy(-10_000) }.apply {
            contentDescription = "后退 10 秒"
            isEnabled = false
        }
        forwardButton = AgentStyle.button(context, "+10s", subtle = true) { seekBy(10_000) }.apply {
            contentDescription = "前进 10 秒"
            isEnabled = false
        }
        muteButton = AgentStyle.button(context, "静音", subtle = true) { toggleMute() }.apply {
            contentDescription = "静音或取消静音"
            isEnabled = false
        }
        buttonRow.addView(playButton, LayoutParams(dp(84), dp(44)).apply { marginEnd = dp(6) })
        buttonRow.addView(backButton, LayoutParams(dp(64), dp(44)).apply { marginEnd = dp(6) })
        buttonRow.addView(forwardButton, LayoutParams(dp(64), dp(44)).apply { marginEnd = dp(6) })
        buttonRow.addView(View(context), LayoutParams(0, 1, 1f))
        buttonRow.addView(muteButton, LayoutParams(dp(80), dp(44)))
        controls.addView(buttonRow, LayoutParams(-1, -2).apply { topMargin = dp(8) })
        controls.addView(statusLabel, LayoutParams(-1, -2).apply { topMargin = dp(6) })
        addView(controls, LayoutParams(-1, -2))

        seekBar.setOnSeekBarChangeListener(object : SeekBar.OnSeekBarChangeListener {
            override fun onProgressChanged(bar: SeekBar?, progress: Int, fromUser: Boolean) {
                if (fromUser) currentTime.text = formatTime(progress)
            }
            override fun onStartTrackingTouch(bar: SeekBar?) {
                scrubbing = true
            }
            override fun onStopTrackingTouch(bar: SeekBar?) {
                scrubbing = false
                val target = bar?.progress ?: return
                val mp = player ?: return
                if (!prepared || isClosed) return
                loadingLabel.text = "正在跳转缓冲…"
                loadingBox.visibility = View.VISIBLE
                statusLabel.text = "正在按需加载新位置…"
                runCatching { mp.seekTo(target) }
            }
        })

        texture.surfaceTextureListener = object : TextureView.SurfaceTextureListener {
            override fun onSurfaceTextureAvailable(st: SurfaceTexture, width: Int, height: Int) {
                if (isClosed) return
                surface?.release()
                val nextSurface = Surface(st)
                surface = nextSurface
                runCatching { player?.setSurface(nextSurface) }
                updateVideoBounds()
            }
            override fun onSurfaceTextureSizeChanged(st: SurfaceTexture, width: Int, height: Int) {
                updateVideoBounds()
            }
            override fun onSurfaceTextureDestroyed(st: SurfaceTexture): Boolean {
                runCatching { player?.setSurface(null) }
                surface?.release()
                surface = null
                return true
            }
            override fun onSurfaceTextureUpdated(st: SurfaceTexture) = Unit
        }

        startPlayer()
    }

    val isPlaying: Boolean
        get() = !isClosed && prepared && runCatching { player?.isPlaying == true }.getOrDefault(false)

    private fun startPlayer() {
        if (isClosed || source.isClosed) return
        releasePlayerOnly()
        prepared = false
        errorBox.visibility = View.GONE
        loadingLabel.text = "正在缓冲视频…"
        loadingBox.visibility = View.VISIBLE
        statusLabel.text = "流式播放 · 正在读取视频元信息…"
        setControlsEnabled(false)

        val mp = MediaPlayer()
        player = mp
        val setup = runCatching {
            mp.setAudioAttributes(
                AudioAttributes.Builder()
                    .setUsage(AudioAttributes.USAGE_MEDIA)
                    .setContentType(AudioAttributes.CONTENT_TYPE_MOVIE)
                    .build()
            )
            surface?.let { mp.setSurface(it) }
            mp.setOnVideoSizeChangedListener { _, w, h ->
                if (isClosed || player !== mp) return@setOnVideoSizeChangedListener
                videoWidth = w
                videoHeight = h
                updateVideoBounds()
            }
            mp.setOnPreparedListener {
                if (isClosed || player !== mp) return@setOnPreparedListener
                prepared = true
                loadingBox.visibility = View.GONE
                errorBox.visibility = View.GONE
                val dur = runCatching { mp.duration }.getOrDefault(0).coerceAtLeast(0)
                seekBar.max = dur
                seekBar.progress = 0
                currentTime.text = formatTime(0)
                totalTime.text = formatTime(dur)
                setControlsEnabled(true)
                applyMute(mp)
                runCatching { mp.start() }
                updatePlayButton()
                statusLabel.text = "流式播放 · 按需分片加载"
                main.removeCallbacks(progressTicker)
                main.post(progressTicker)
            }
            mp.setOnSeekCompleteListener {
                if (isClosed || player !== mp) return@setOnSeekCompleteListener
                loadingBox.visibility = View.GONE
                statusLabel.text = if (isPlaying) "流式播放 · 按需分片加载" else "已暂停"
            }
            mp.setOnInfoListener { _, what, _ ->
                if (isClosed || player !== mp) return@setOnInfoListener false
                when (what) {
                    MediaPlayer.MEDIA_INFO_BUFFERING_START -> {
                        loadingLabel.text = "正在按需缓冲…"
                        loadingBox.visibility = View.VISIBLE
                        statusLabel.text = "缓冲中…"
                    }
                    MediaPlayer.MEDIA_INFO_BUFFERING_END,
                    MediaPlayer.MEDIA_INFO_VIDEO_RENDERING_START -> {
                        loadingBox.visibility = View.GONE
                        statusLabel.text = "流式播放 · 按需分片加载"
                    }
                }
                false
            }
            mp.setOnCompletionListener {
                if (isClosed || player !== mp) return@setOnCompletionListener
                main.removeCallbacks(progressTicker)
                seekBar.progress = seekBar.max
                currentTime.text = formatTime(seekBar.max)
                updatePlayButton()
                statusLabel.text = "播放完成 · 点击重播"
            }
            mp.setOnErrorListener { _, _, _ ->
                if (isClosed || player !== mp) return@setOnErrorListener true
                showError("当前设备无法解码或加载此视频（${source.mediaType.ifBlank { "video" }}），可下载或分享后用系统播放器打开。")
                true
            }
            mp.setDataSource(source.toMediaDataSource())
            mp.prepareAsync()
        }
        if (setup.isFailure) {
            showError("视频播放器初始化失败，请点击重试或下载原文件查看。")
        }
    }

    private fun togglePlayback() {
        if (isClosed || !prepared) return
        val mp = player ?: return
        runCatching {
            if (mp.isPlaying) {
                mp.pause()
                main.removeCallbacks(progressTicker)
                statusLabel.text = "已暂停"
            } else {
                mp.start()
                statusLabel.text = "流式播放 · 按需分片加载"
                main.removeCallbacks(progressTicker)
                main.post(progressTicker)
            }
        }
        updatePlayButton()
    }

    private fun seekBy(deltaMs: Int) {
        if (isClosed || !prepared) return
        val mp = player ?: return
        val dur = runCatching { mp.duration }.getOrDefault(0).coerceAtLeast(0)
        if (dur <= 0) return
        val cur = runCatching { mp.currentPosition }.getOrDefault(0)
        val target = (cur + deltaMs).coerceIn(0, dur)
        seekBar.progress = target
        currentTime.text = formatTime(target)
        loadingLabel.text = "正在跳转缓冲…"
        loadingBox.visibility = View.VISIBLE
        runCatching { mp.seekTo(target) }
    }

    private fun toggleMute() {
        if (isClosed) return
        muted = !muted
        player?.let(::applyMute)
        muteButton.text = if (muted) "取消静音" else "静音"
    }

    private fun applyMute(mp: MediaPlayer) {
        val vol = if (muted) 0f else 1f
        runCatching { mp.setVolume(vol, vol) }
    }

    private fun setControlsEnabled(enabled: Boolean) {
        playButton.isEnabled = enabled
        backButton.isEnabled = enabled
        forwardButton.isEnabled = enabled
        muteButton.isEnabled = enabled
        seekBar.isEnabled = enabled
    }

    private fun updatePlayButton() {
        playButton.text = if (isPlaying) "暂停" else "播放"
    }

    private fun updateVideoBounds() {
        val sw = stage.width
        val sh = stage.height
        if (sw <= 0 || sh <= 0) return
        val lp = (texture.layoutParams as? FrameLayout.LayoutParams) ?: FrameLayout.LayoutParams(-1, -1, Gravity.CENTER)
        if (videoWidth > 0 && videoHeight > 0) {
            val scale = minOf(sw.toFloat() / videoWidth.toFloat(), sh.toFloat() / videoHeight.toFloat())
            lp.width = (videoWidth * scale).toInt().coerceAtLeast(1)
            lp.height = (videoHeight * scale).toInt().coerceAtLeast(1)
        } else {
            lp.width = sw
            lp.height = sh
        }
        lp.gravity = Gravity.CENTER
        texture.layoutParams = lp
    }

    private fun showError(message: String) {
        releasePlayerOnly()
        prepared = false
        setControlsEnabled(false)
        loadingBox.visibility = View.GONE
        errorLabel.text = message
        errorBox.visibility = View.VISIBLE
        statusLabel.text = "播放不可用"
    }

    fun pause() {
        if (isClosed || !prepared) return
        runCatching {
            val mp = player ?: return
            if (mp.isPlaying) {
                mp.pause()
                main.removeCallbacks(progressTicker)
                updatePlayButton()
                statusLabel.text = "已暂停"
            }
        }
    }

    private fun releasePlayerOnly() {
        main.removeCallbacks(progressTicker)
        val old = player
        player = null
        if (old != null) {
            runCatching { old.setSurface(null) }
            teardown.execute {
                runCatching { old.stop() }
                runCatching { old.reset() }
                runCatching { old.release() }
            }
        }
    }

    fun close() {
        if (isClosed) return
        isClosed = true
        main.removeCallbacks(progressTicker)
        texture.surfaceTextureListener = null
        // Close source first so any native MediaExtractor readAt unblocks immediately.
        source.close()
        val oldPlayer = player
        player = null
        val oldSurface = surface
        surface = null
        teardown.execute {
            if (oldPlayer != null) {
                runCatching { oldPlayer.setSurface(null) }
                runCatching { oldPlayer.stop() }
                runCatching { oldPlayer.reset() }
                runCatching { oldPlayer.release() }
            }
            runCatching { oldSurface?.release() }
        }
        teardown.shutdown()
    }

    private fun dp(n: Int) = (n * resources.displayMetrics.density).toInt()

    companion object {
        fun formatTime(ms: Int): String {
            val totalSeconds = (ms.coerceAtLeast(0)) / 1000
            val hours = totalSeconds / 3600
            val minutes = (totalSeconds % 3600) / 60
            val seconds = totalSeconds % 60
            return if (hours > 0) {
                String.format(Locale.ROOT, "%d:%02d:%02d", hours, minutes, seconds)
            } else {
                String.format(Locale.ROOT, "%02d:%02d", minutes, seconds)
            }
        }
    }
}
