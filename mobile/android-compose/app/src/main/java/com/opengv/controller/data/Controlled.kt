package com.opengv.controller.data

import android.content.Context
import android.provider.Settings
import kotlin.random.Random

/** 本机被控身份：稳定的设备 ID，加上可刷新的 6 位验证码。 */
object Controlled {
    private const val PREFS = "ogv-controlled"

    fun deviceId(ctx: Context): String {
        val prefs = ctx.getSharedPreferences(PREFS, Context.MODE_PRIVATE)
        prefs.getString("id", null)?.let { return it }
        val raw = Settings.Secure.getString(ctx.contentResolver, Settings.Secure.ANDROID_ID) ?: "ogv"
        val seed = (raw.hashCode().toLong() and 0xFFFFFFFFL).toString().padStart(9, '7')
        val id = seed.take(9).chunked(3).joinToString(" ")
        prefs.edit().putString("id", id).apply()
        return id
    }

    fun code(ctx: Context): String {
        val prefs = ctx.getSharedPreferences(PREFS, Context.MODE_PRIVATE)
        prefs.getString("code", null)?.let { return it }
        return refresh(ctx)
    }

    fun refresh(ctx: Context): String {
        val next = (100000 + Random.nextInt(900000)).toString()
        ctx.getSharedPreferences(PREFS, Context.MODE_PRIVATE).edit().putString("code", next).apply()
        return next
    }
}