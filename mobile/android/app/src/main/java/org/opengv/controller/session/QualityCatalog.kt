package org.opengv.controller.session

/**
 * Picture tiers, in the same order and with the same numbers as the desktop client
 * (internal/desktopui/remote_options.go sessionQualityModes). A mobile user must not
 * receive a different profile than a desktop user asking for the same tier.
 */
internal data class QualityTier(
    val label: String,
    val kbps: Int,
    val fps: Int,
    val minWidth: Int = 0,
    val minHeight: Int = 0,
)

internal object QualityCatalog {
    const val MIN_KBPS = 1000
    const val MAX_KBPS = 200000
    const val MIN_FPS = 15
    const val MAX_FPS = 240

    /** A host that never advertised maxQualityFps still enforces the desktop client's legacy cap. */
    const val LEGACY_FPS = 144

    /** Refresh-rate rounding slack, identical to cmd/opengv qualityHzSlack. */
    const val HZ_SLACK = 2

    val tiers = listOf(
        QualityTier("流畅", 2000, 30),
        QualityTier("均衡", 8000, 60),
        QualityTier("高清", 14000, 60),
        QualityTier("超清", 30000, 60),
        QualityTier("4K60", 40000, 60, 3840, 2160),
        QualityTier("4K120", 60000, 120, 3840, 2160),
        QualityTier("4K240", 80000, 240, 3840, 2160),
    )

    /** "80" and "1.5", never "80.0": the same text the desktop chip prints. */
    fun mbps(kbps: Int): String {
        val whole = kbps / 1000
        val tenth = (kbps % 1000) / 100
        val hundredth = (kbps % 100) / 10
        return when {
            tenth == 0 && hundredth == 0 -> "$whole"
            hundredth == 0 -> "$whole.$tenth"
            else -> "$whole.$tenth$hundredth"
        }
    }

    fun detail(tier: QualityTier) = "${mbps(tier.kbps)} Mbps · ${tier.fps} fps"

    /** Highest cadence the host can honour, mirroring internal/mobilelive fpsLimitLocked. */
    fun fpsLimit(peerMaxFps: Int, peerHz: Int): Int {
        var limit = if (peerMaxFps in 1..MAX_FPS) peerMaxFps else LEGACY_FPS
        if (limit > MAX_FPS) limit = MAX_FPS
        if (peerHz > 0) limit = minOf(limit, peerHz)
        return limit
    }

    fun fpsSupported(fps: Int, limit: Int) = fps <= 0 || fps <= limit + HZ_SLACK

    fun labelFor(kbps: Int, fps: Int): String = tiers.firstOrNull { it.kbps == kbps && it.fps == fps }?.label ?: "自定义"

    /** Frame rates offered by the frame-rate row, mirroring the desktop panel. */
    val frameRates = listOf(0, 30, 60, 90, 120, 144, 240)
}

/**
 * What the host can run, what we asked for, and what it actually applied. Every string
 * here is derived from the session status; nothing is guessed and nothing is optimistic.
 */
internal data class QualityView(
    val supported: Boolean = false,
    val pending: Boolean = false,
    val appliedKbps: Int = 0,
    val appliedFps: Int = 0,
    val appliedColor: Int = 0,
    val requestedKbps: Int = 0,
    val requestedFps: Int = 0,
    val peerMaxFps: Int = 0,
    val peerHz: Int = 0,
    val width: Int = 0,
    val height: Int = 0,
) {
    val limit: Int get() = QualityCatalog.fpsLimit(peerMaxFps, peerHz)

    /** Bitrate the host is known to run; 0 means it has not reported one yet. */
    val knownKbps: Int get() = if (appliedKbps > 0) appliedKbps else 0

    fun tierBlock(tier: QualityTier): String? = when {
        !supported -> "被控端不支持画质调整"
        tier.minWidth > 0 && (width <= 0 || width < tier.minWidth || height < tier.minHeight) ->
            if (width <= 0) "尚未获知被控端采集尺寸" else "当前采集 ${width}×${height}，该档需要 ${tier.minWidth}×${tier.minHeight}"
        !QualityCatalog.fpsSupported(tier.fps, limit) -> "被控端最高 ${limit} fps"
        else -> null
    }

    /** Right-hand value of the 预设画质 row; the row tail is the whole point of §3.2. */
    fun summary(): String = when {
        !supported -> "不支持"
        pending && requestedKbps > 0 -> "已请求 ${QualityCatalog.mbps(requestedKbps)} Mbps · ${requestedFps} fps，等待确认"
        appliedKbps > 0 -> "${QualityCatalog.labelFor(appliedKbps, appliedFps)} · ${QualityCatalog.mbps(appliedKbps)} Mbps · ${appliedFps} fps"
        else -> "等待被控端上报"
    }

    /** A downgrade the host actually applied, in the desktop client's wording. */
    fun appliedNote(): String? {
        if (!supported || pending) return null
        val parts = ArrayList<String>(2)
        if (requestedKbps > 0 && appliedKbps > 0 && appliedKbps < requestedKbps) {
            parts.add("被控端已下调目标码率（请求 ${QualityCatalog.mbps(requestedKbps)} Mbps，实际 ${QualityCatalog.mbps(appliedKbps)} Mbps）")
        }
        if (requestedFps > 0 && appliedFps > 0 && appliedFps != requestedFps) {
            parts.add("帧率已按被控端支持的值应用（请求 ${requestedFps} fps，实际 ${appliedFps} fps）")
        }
        return if (parts.isEmpty()) null else parts.joinToString("；")
    }

    fun ceilingNote(): String = when {
        !supported -> "被控端未声明画质设置能力，只能使用它当前的默认画质。"
        peerHz > 0 && limit == peerHz -> "被控端显示器最高 $peerHz Hz，高于该刷新率的帧率会按实际刷新率降级。"
        peerMaxFps > 0 -> "被控端最高支持 $peerMaxFps fps，超出部分会按该值请求。"
        else -> "被控端未声明高刷新率能力，最高按 ${QualityCatalog.LEGACY_FPS} fps 请求。"
    }

    fun colourNote(): String? = when (appliedColor) {
        1 -> "被控端以真彩 4:4:4 编码"
        2 -> "被控端以 HDR 10 位编码"
        else -> null
    }
}