package com.opengv.desktop.bridge

internal data class QualityTarget(val kbps: Int, val fps: Int)

internal fun qualityTarget(tier: Long, customMbps: Int, saver: Boolean): QualityTarget {
    if (saver) return QualityTarget(1000, 15)
    val preset = when (tier) {
        2L -> QualityTarget(45000, 144)
        1L -> QualityTarget(8000, 60)
        else -> QualityTarget(2000, 30)
    }
    return if (customMbps in 1..100) preset.copy(kbps = customMbps * 1000) else preset
}
