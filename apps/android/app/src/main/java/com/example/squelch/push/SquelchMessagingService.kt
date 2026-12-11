package com.example.squelch.push

import android.Manifest
import android.app.PendingIntent
import android.content.Context
import android.content.Intent
import android.content.pm.PackageManager
import android.net.Uri
import androidx.core.app.NotificationCompat
import androidx.core.app.NotificationManagerCompat
import androidx.core.content.ContextCompat
import com.example.squelch.BuildConfig
import com.example.squelch.MainActivity
import com.example.squelch.R
import com.example.squelch.SquelchApp
import com.example.squelch.core.prefs.FollowSnapshot
import com.google.firebase.messaging.FirebaseMessaging
import com.google.firebase.messaging.FirebaseMessagingService
import com.google.firebase.messaging.RemoteMessage
import kotlinx.coroutines.launch
import kotlinx.coroutines.tasks.await

/**
 * FCM: registers the token with POST /v1/devices/push-token and shows event alerts. Payloads come from
 * `push.requests` (title, body, deep_link). Caps, quiet hours and the hijack/banter rules are applied
 * server-side by services/notifier; the client only renders.
 */
class SquelchMessagingService : FirebaseMessagingService() {
    override fun onNewToken(token: String) {
        val app = application as SquelchApp
        app.container.appScope.launch { runCatching { app.container.api.registerPushToken(token) } }
    }

    override fun onMessageReceived(message: RemoteMessage) {
        val title = message.data["title"] ?: message.notification?.title ?: return
        val body = message.data["body"] ?: message.notification?.body.orEmpty()
        val link = message.data["deep_link"]
        showAlert(this, title, body, link, message.data["event_id"]?.hashCode() ?: title.hashCode())
    }

    companion object {
        /** Enables FCM after onboarding (auto-init is off in the manifest) and uploads the token. */
        suspend fun enable(context: Context, register: suspend (String) -> Unit) {
            if (!BuildConfig.FCM_ENABLED) return
            runCatching {
                FirebaseMessaging.getInstance().isAutoInitEnabled = true
                register(FirebaseMessaging.getInstance().token.await())
            }
        }

        fun showAlert(context: Context, title: String, body: String, deepLink: String?, id: Int) {
            if (ContextCompat.checkSelfPermission(context, Manifest.permission.POST_NOTIFICATIONS) != PackageManager.PERMISSION_GRANTED) return
            val intent = Intent(context, MainActivity::class.java).apply {
                action = Intent.ACTION_VIEW
                if (deepLink != null) data = Uri.parse(deepLink)
                addFlags(Intent.FLAG_ACTIVITY_SINGLE_TOP)
            }
            val pi = PendingIntent.getActivity(context, id, intent, PendingIntent.FLAG_IMMUTABLE or PendingIntent.FLAG_UPDATE_CURRENT)
            val n = NotificationCompat.Builder(context, SquelchApp.CHANNEL_ALERTS)
                .setSmallIcon(R.drawable.ic_notification)
                .setContentTitle(title)
                .setContentText(body)
                .setStyle(NotificationCompat.BigTextStyle().bigText(body))
                .setContentIntent(pi)
                .setAutoCancel(true)
                .setCategory(NotificationCompat.CATEGORY_EVENT)
                .build()
            NotificationManagerCompat.from(context).notify(id, n)
        }
    }
}

/** Ongoing notification for the followed flight (callsign, route, altitude, controller, last line). */
object FollowNotifier {
    private const val ID = 4242

    fun show(context: Context, s: FollowSnapshot) {
        if (ContextCompat.checkSelfPermission(context, Manifest.permission.POST_NOTIFICATIONS) != PackageManager.PERMISSION_GRANTED) return
        val intent = Intent(context, MainActivity::class.java).apply {
            action = Intent.ACTION_VIEW
            data = Uri.parse("${BuildConfig.URL_SCHEME}://aircraft/${s.icao24}")
        }
        val pi = PendingIntent.getActivity(context, ID, intent, PendingIntent.FLAG_IMMUTABLE or PendingIntent.FLAG_UPDATE_CURRENT)
        val alt = s.altitudeFt?.let { "%,d ft".format(it) }
        val line1 = listOfNotNull(s.route.takeIf { it.isNotBlank() }, alt, s.controller).joinToString(" · ")
        val n = NotificationCompat.Builder(context, SquelchApp.CHANNEL_FOLLOW)
            .setSmallIcon(R.drawable.ic_notification)
            .setContentTitle("Following ${s.callsign}")
            .setContentText(line1)
            .setStyle(NotificationCompat.BigTextStyle().bigText(listOfNotNull(line1, s.lastLine?.let { "“$it”" }).joinToString("\n")))
            .setOngoing(true)
            .setOnlyAlertOnce(true)
            .setSilent(true)
            .setContentIntent(pi)
            .setCategory(NotificationCompat.CATEGORY_STATUS)
            .build()
        NotificationManagerCompat.from(context).notify(ID, n)
    }

    fun clear(context: Context) = NotificationManagerCompat.from(context).cancel(ID)
}
