package dev.herdr.companion

import android.app.Activity
import android.app.AlertDialog
import android.content.Context
import android.content.Intent
import android.os.PowerManager
import android.provider.Settings
import android.widget.Button
import android.widget.LinearLayout
import android.widget.Toast
import android.widget.TextView
import org.json.JSONObject

object MonitorSettingsUi {
    fun show(activity: Activity, enable: () -> Unit, changed: () -> Unit): AlertDialog {
        MonitorNotifications.createChannels(activity)
        val prefs = MonitorPreferences(activity)
        val enabled = AgentMonitorService.active
        val exempt = activity.getSystemService(PowerManager::class.java).isIgnoringBatteryOptimizations(activity.packageName)
        val text = buildString {
            append("• 开启后默认关注所有 Agent（可在单个 Agent 的 ⋯ 菜单单独静音）。\n")
            append("• 通知只展示电脑、工作空间、Agent 名称与用时，不含对话正文。\n")
            append("• 使用手机常驻连接，约 15 秒检查一次；强行停止、重启手机或断网期间不保证实时通知。\n")
            append("• 电池优化：${if (exempt) "已允许后台不优化" else "仍受限制，建议在系统电池设置中放行"}。")
        }
        val d = { v: Int -> AgentStyle.dp(activity, v) }
        val body = LinearLayout(activity).apply { orientation = LinearLayout.VERTICAL; setPadding(d(20), d(12), d(20), d(8)) }
        val statusCard = LinearLayout(activity).apply {
            orientation = LinearLayout.VERTICAL; setPadding(d(14), d(12), d(14), d(12))
            background = AgentStyle.shape(activity, AgentStyle.background, 12, AgentStyle.border)
        }
        statusCard.addView(TextView(activity).apply {
            this.text = if (enabled) "正在常驻监控 · ${AgentMonitorService.lastStatus}" else "常驻监控未运行"
            textSize = 14f; typeface = AgentStyle.medium; setTextColor(if (enabled) AgentStyle.accent else AgentStyle.ink)
        })
        if (prefs.error().isNotBlank()) statusCard.addView(TextView(activity).apply { this.text = prefs.error(); textSize = 12f; setTextColor(AgentStyle.warning); setPadding(0, d(4), 0, 0) })
        val soundStatus = TextView(activity).apply { textSize = 12f; setTextColor(AgentStyle.muted); setPadding(0, d(4), 0, 0) }
        fun updateSoundStatus() { soundStatus.text = activity.getString(R.string.monitor_sound_status, MonitorNotifications.completionSoundStatus(activity)) }
        updateSoundStatus(); statusCard.addView(soundStatus)
        body.addView(statusCard, LinearLayout.LayoutParams(-1, -2).apply { bottomMargin = d(12) })
        body.addView(AgentStyle.button(activity, "测试完成提醒") {
            val posted = MonitorNotifications.testCompletion(activity); updateSoundStatus()
            Toast.makeText(activity, if (posted) "已发送测试通知；若没有声音，请检查下方声音设置、通知音量和勿扰模式" else "测试通知未发送，请先在系统设置中允许完成提醒", Toast.LENGTH_LONG).show()
        }, LinearLayout.LayoutParams(-1, -2).apply { bottomMargin = d(8) })
        body.addView(AgentStyle.button(activity, "完成提醒声音与弹出设置") {
            openCompletionSettings(activity)
        }, LinearLayout.LayoutParams(-1, -2).apply { bottomMargin = d(14) })
        body.addView(TextView(activity).apply { this.text = text; textSize = 13f; setTextColor(AgentStyle.muted); setLineSpacing(0f, 1.35f) })
        val dialog = AlertDialog.Builder(activity).setTitle("常驻监控 / 完成提醒").setView(android.widget.ScrollView(activity).apply { addView(body) })
            .setPositiveButton(if (enabled) "停止监控" else "开启常驻监控") { _, _ -> if (enabled) { AgentMonitorService.stop(activity); changed() } else enable() }
            .setNeutralButton("系统设置") { _, _ ->
                AlertDialog.Builder(activity).setTitle("监控权限与电池设置").setItems(arrayOf("通知、声音与弹出设置", "电池优化设置")) { _, index ->
                    val intent = if (index == 0) Intent(Settings.ACTION_APP_NOTIFICATION_SETTINGS).putExtra(Settings.EXTRA_APP_PACKAGE, activity.packageName) else Intent(Settings.ACTION_IGNORE_BATTERY_OPTIMIZATION_SETTINGS)
                    runCatching { activity.startActivity(intent) }.onFailure { android.widget.Toast.makeText(activity, "请从系统设置中找到 Herdr Pocket 的通知与电池权限", android.widget.Toast.LENGTH_LONG).show() }
                }.show()
            }.setNegativeButton("关闭", null).create()
        dialog.show()
        val observer = dialog.window?.decorView?.viewTreeObserver
        val focusListener = android.view.ViewTreeObserver.OnWindowFocusChangeListener { focused -> if (focused) updateSoundStatus() }
        observer?.addOnWindowFocusChangeListener(focusListener)
        dialog.setOnDismissListener { if (observer?.isAlive == true) observer.removeOnWindowFocusChangeListener(focusListener) }
        return dialog
    }
    private fun openCompletionSettings(activity: Activity) {
        runCatching { activity.startActivity(MonitorNotifications.completionSettingsIntent(activity)) }.onFailure {
            runCatching { activity.startActivity(Intent(Settings.ACTION_APP_NOTIFICATION_SETTINGS).putExtra(Settings.EXTRA_APP_PACKAGE, activity.packageName)) }
                .onFailure { Toast.makeText(activity, "请在系统设置 → Herdr Pocket → 通知 → Agent 完成提醒中开启声音", Toast.LENGTH_LONG).show() }
        }
    }
    fun muteLabel(context: Context, relay: String, agent: JSONObject): String = runCatching {
        if (MonitorPreferences(context).muted(MonitorIdentity.key(relay, agent))) "开启此 Agent 完成提醒" else "关闭此 Agent 完成提醒"
    }.getOrDefault("完成提醒暂不可用")
    fun toggle(context: Context, relay: String, agent: JSONObject) {
        runCatching {
            val key = MonitorIdentity.key(relay, agent); val prefs = MonitorPreferences(context); val next = !prefs.muted(key)
            prefs.mute(key, next); AgentMonitorService.policyChanged(context, key)
            context.getSystemService(android.app.NotificationManager::class.java).cancel("completed:$key", 1)
            android.widget.Toast.makeText(context, if (next) "已关闭此 Agent 的完成提醒，其他 Agent 不受影响" else "已开启此 Agent 的完成提醒（需开启常驻监控）", android.widget.Toast.LENGTH_LONG).show()
        }.onFailure { android.widget.Toast.makeText(context, "无法更新此 Agent 的提醒设置，请刷新后重试", android.widget.Toast.LENGTH_LONG).show() }
    }
}
