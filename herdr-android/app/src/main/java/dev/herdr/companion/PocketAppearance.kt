package dev.herdr.companion

import android.app.Activity
import android.content.Context
import androidx.core.view.WindowCompat

internal data class PocketPalette(
    val background: Int,
    val panel: Int,
    val raised: Int,
    val ink: Int,
    val muted: Int,
    val accent: Int,
    val onAccent: Int,
    val border: Int,
    val selected: Int,
    val warning: Int,
    val error: Int,
)

internal enum class PocketTheme(val id: String, val title: String, val description: String, val dark: Boolean, val style: Int, val colors: PocketPalette) {
    PORCELAIN("porcelain", "晴瓷白", "默认 · 清透瓷白与翡翠绿", false, R.style.Theme_HerdrPocket_Porcelain, PocketPalette(
        0xffffffff.toInt(), 0xfff5f7f9.toInt(), 0xffebf0f4.toInt(), 0xff111827.toInt(), 0xff4b5563.toInt(), 0xff0d6e66.toInt(), 0xffffffff.toInt(), 0xffdfe5ec.toInt(), 0xffdff2ee.toInt(), 0xff9a4a06.toInt(), 0xffb91c1c.toInt()
    )),
    CLOUD("cloud", "云白蓝", "明亮浅色 · 经典蓝色", false, R.style.Theme_HerdrPocket_Cloud, PocketPalette(
        0xffffffff.toInt(), 0xfff5f7fb.toInt(), 0xffe9eff7.toInt(), 0xff152232.toInt(), 0xff4b5e73.toInt(), 0xff19569f.toInt(), 0xffffffff.toInt(), 0xffd8e1ec.toInt(), 0xffdceafc.toInt(), 0xff8c5308.toInt(), 0xffb42b33.toInt()
    )),
    PAPER("paper", "暖纸棕", "暖白纸色 · 沉稳棕色", false, R.style.Theme_HerdrPocket_Paper, PocketPalette(
        0xfffcfaf6.toInt(), 0xfff5f0e7.toInt(), 0xffece4d7.toInt(), 0xff2b241b.toInt(), 0xff5d5041.toInt(), 0xff775026.toInt(), 0xffffffff.toInt(), 0xffdfd5c6.toInt(), 0xffe8ddcc.toInt(), 0xff7d4f0a.toInt(), 0xffa83432.toInt()
    )),
    MINT("mint", "薄荷深色", "柔和石板灰 · 薄荷绿", true, R.style.Theme_HerdrPocket, PocketPalette(
        0xff181d22.toInt(), 0xff20262d.toInt(), 0xff29313a.toInt(), 0xffedf1f5.toInt(), 0xffa3aebc.toInt(), 0xff7ee0c6.toInt(), 0xff0d2922.toInt(), 0xff35404b.toInt(), 0xff243b35.toInt(), 0xfff0c27b.toInt(), 0xfffca5a5.toInt()
    )),
    MIDNIGHT("midnight", "午夜蓝", "深蓝背景 · 清晰冷蓝", true, R.style.Theme_HerdrPocket_Midnight, PocketPalette(
        0xff141c2b.toInt(), 0xff1c273b.toInt(), 0xff25344f.toInt(), 0xffe8effa.toInt(), 0xffabbbd4.toInt(), 0xff9cc7ff.toInt(), 0xff102542.toInt(), 0xff394d6b.toInt(), 0xff243b58.toInt(), 0xfff1c68e.toInt(), 0xffffb4ab.toInt()
    )),
    PLUM("plum", "石墨紫", "石墨灰底 · 柔和薰衣草紫", true, R.style.Theme_HerdrPocket_Plum, PocketPalette(
        0xff1c1924.toInt(), 0xff252130.toInt(), 0xff302b3e.toInt(), 0xfff1ebf7.toInt(), 0xffbbb0ca.toInt(), 0xffd4b7f5.toInt(), 0xff2d1947.toInt(), 0xff483f56.toInt(), 0xff3a2f4a.toInt(), 0xffefc58e.toInt(), 0xffffb2bb.toInt()
    ));

    companion object {
        fun fromId(id: String?) = entries.firstOrNull { it.id == id } ?: PORCELAIN
    }
}

/** Local display settings only. Never recreate an Activity or touch Relay/credential state. */
internal object PocketAppearance {
    private const val PREFERENCES = "pocket-appearance"
    private const val THEME = "theme"
    var current: PocketTheme = PocketTheme.PORCELAIN
        private set

    fun load(context: Context): PocketTheme {
        val saved = runCatching { context.getSharedPreferences(PREFERENCES, Context.MODE_PRIVATE).getString(THEME, null) }.getOrNull()
        current = PocketTheme.fromId(saved)
        return current
    }

    fun save(context: Context, choice: PocketTheme): Boolean {
        if (!context.getSharedPreferences(PREFERENCES, Context.MODE_PRIVATE).edit().putString(THEME, choice.id).commit()) return false
        current = choice
        return true
    }

    fun applyWindow(activity: Activity) {
        activity.setTheme(current.style)
        activity.window.statusBarColor = current.colors.background
        activity.window.navigationBarColor = current.colors.background
        WindowCompat.getInsetsController(activity.window, activity.window.decorView).apply {
            isAppearanceLightStatusBars = !current.dark
            isAppearanceLightNavigationBars = !current.dark
        }
    }
}
