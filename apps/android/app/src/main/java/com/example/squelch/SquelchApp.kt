package com.example.squelch

import android.app.Application
import android.app.NotificationChannel
import android.app.NotificationManager
import com.example.squelch.di.AppContainer
import org.maplibre.android.MapLibre

class SquelchApp : Application() {
    lateinit var container: AppContainer
        private set

    override fun onCreate() {
        super.onCreate()
        MapLibre.getInstance(this)
        createChannels()
        container = AppContainer(this)
        container.bootstrap()
    }

    private fun createChannels() {
        val nm = getSystemService(NotificationManager::class.java)
        nm.createNotificationChannels(
            listOf(
                NotificationChannel(CHANNEL_ALERTS, getString(R.string.channel_alerts), NotificationManager.IMPORTANCE_HIGH),
                NotificationChannel(CHANNEL_FOLLOW, getString(R.string.channel_follow), NotificationManager.IMPORTANCE_LOW),
                NotificationChannel(CHANNEL_REMINDERS, getString(R.string.channel_reminders), NotificationManager.IMPORTANCE_DEFAULT),
            ),
        )
    }

    companion object {
        const val CHANNEL_ALERTS = "alerts"
        const val CHANNEL_FOLLOW = "follow"
        const val CHANNEL_REMINDERS = "reminders"
    }
}
