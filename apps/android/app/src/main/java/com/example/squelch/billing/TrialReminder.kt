package com.example.squelch.billing

import android.Manifest
import android.app.PendingIntent
import android.content.Context
import android.content.Intent
import android.content.pm.PackageManager
import android.net.Uri
import androidx.core.app.NotificationCompat
import androidx.core.app.NotificationManagerCompat
import androidx.core.content.ContextCompat
import androidx.work.CoroutineWorker
import androidx.work.ExistingWorkPolicy
import androidx.work.OneTimeWorkRequestBuilder
import androidx.work.WorkManager
import androidx.work.WorkerParameters
import androidx.work.workDataOf
import com.example.squelch.APP_NAME
import com.example.squelch.MainActivity
import com.example.squelch.R
import com.example.squelch.SquelchApp
import java.time.Duration
import java.time.Instant

/**
 * Day-5 trial reminder as a local notification (BUSINESS_LOGIC §6.6), in addition to the server push from
 * the entitlement webhook. Scheduled at purchase, cancelled when the user cancels (willRenew false).
 */
class TrialReminderScheduler(private val context: Context) {
    fun schedule(at: Instant, priceFormatted: String?) {
        val delay = Duration.between(Instant.now(), at)
        if (delay.isNegative) return
        val req = OneTimeWorkRequestBuilder<TrialReminderWorker>()
            .setInitialDelay(delay)
            .setInputData(workDataOf(KEY_PRICE to priceFormatted))
            .build()
        WorkManager.getInstance(context).enqueueUniqueWork(WORK_NAME, ExistingWorkPolicy.REPLACE, req)
    }

    fun cancel() {
        WorkManager.getInstance(context).cancelUniqueWork(WORK_NAME)
    }

    companion object {
        const val WORK_NAME = "trial-day5-reminder"
        const val KEY_PRICE = "price"
    }
}

class TrialReminderWorker(context: Context, params: WorkerParameters) : CoroutineWorker(context, params) {
    override suspend fun doWork(): Result {
        val ctx = applicationContext
        if (ContextCompat.checkSelfPermission(ctx, Manifest.permission.POST_NOTIFICATIONS) != PackageManager.PERMISSION_GRANTED) {
            return Result.success()
        }
        val price = inputData.getString(TrialReminderScheduler.KEY_PRICE)
        val open = PendingIntent.getActivity(
            ctx,
            7,
            Intent(Intent.ACTION_VIEW, Uri.parse("https://play.google.com/store/account/subscriptions")),
            PendingIntent.FLAG_IMMUTABLE,
        )
        val app = PendingIntent.getActivity(ctx, 8, Intent(ctx, MainActivity::class.java), PendingIntent.FLAG_IMMUTABLE)
        val text = if (price != null) {
            "Your free week ends in 2 days. Then $price is billed unless you cancel."
        } else {
            "Your free week ends in 2 days. You will be billed unless you cancel."
        }
        val n = NotificationCompat.Builder(ctx, SquelchApp.CHANNEL_REMINDERS)
            .setSmallIcon(R.drawable.ic_notification)
            .setContentTitle("$APP_NAME trial reminder")
            .setContentText(text)
            .setStyle(NotificationCompat.BigTextStyle().bigText(text))
            .setContentIntent(app)
            .addAction(0, "Manage subscription", open)
            .setAutoCancel(true)
            .build()
        NotificationManagerCompat.from(ctx).notify(NOTIFICATION_ID, n)
        return Result.success()
    }

    private companion object {
        const val NOTIFICATION_ID = 5005
    }
}
