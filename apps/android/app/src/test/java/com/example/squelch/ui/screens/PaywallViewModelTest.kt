package com.example.squelch.ui.screens

import android.app.Activity
import com.example.squelch.billing.Billing
import com.example.squelch.billing.BillingState
import com.example.squelch.billing.PurchaseOutcome
import com.example.squelch.domain.Plan
import com.example.squelch.domain.PlanKind
import com.example.squelch.ui.screens.paywall.PaywallViewModel
import com.google.common.truth.Truth.assertThat
import kotlinx.coroutines.flow.MutableStateFlow
import org.junit.Rule
import org.junit.Test

class PaywallViewModelTest {
    @get:Rule val main = MainDispatcherRule()

    private class FakeBilling(var outcome: PurchaseOutcome, val plans: List<Plan>) : Billing {
        override val available = true
        override val state = MutableStateFlow(BillingState())
        var purchased: String? = null

        override suspend fun plans(offeringId: String?) = plans

        override suspend fun purchase(activity: Activity, planId: String): PurchaseOutcome {
            purchased = planId
            if (outcome == PurchaseOutcome.Success) state.value = BillingState(active = true, productId = planId, inTrial = true, willRenew = true)
            return outcome
        }

        override suspend fun restore() = outcome

        override suspend fun logIn(appUserId: String) = Unit

        override suspend fun refresh() = Unit
    }

    private val plans = listOf(
        Plan("weekly", PlanKind.WEEKLY, "$2.99", 2_990_000, "USD"),
        Plan("monthly", PlanKind.MONTHLY, "$7.99", 7_990_000, "USD"),
        Plan("annual", PlanKind.ANNUAL, "$49.99", 49_990_000, "USD", trialDays = 7),
    )
    private val activity: Activity = Activity()

    @Test fun loadsWithoutWeeklyAndPreselectsAnnual() {
        val vm = PaywallViewModel(FakeBilling(PurchaseOutcome.Success, plans), null) { _, _ -> }
        val s = vm.state.value
        assertThat(s.plans.map { it.id }).containsExactly("annual", "monthly").inOrder()
        assertThat(s.selectedId).isEqualTo("annual")
    }

    @Test fun successSchedulesReminderWithTrialDays() {
        var reported: Pair<Int, String?>? = null
        val billing = FakeBilling(PurchaseOutcome.Success, plans)
        val vm = PaywallViewModel(billing, null) { d, p -> reported = d to p }
        vm.purchase(activity)
        assertThat(billing.purchased).isEqualTo("annual")
        assertThat(vm.state.value.success).isTrue()
        assertThat(reported).isEqualTo(7 to "$49.99")
    }

    @Test fun cancelIsNotAFailure() {
        val vm = PaywallViewModel(FakeBilling(PurchaseOutcome.Cancelled, plans), null) { _, _ -> }
        vm.purchase(activity)
        assertThat(vm.state.value.failure).isNull()
        assertThat(vm.state.value.purchasing).isFalse()
    }

    @Test fun failureShowsStoreMessage() {
        val vm = PaywallViewModel(FakeBilling(PurchaseOutcome.Failed("Card declined"), plans), null) { _, _ -> }
        vm.purchase(activity)
        assertThat(vm.state.value.failure).isEqualTo("Card declined")
    }

    @Test fun noPlansMeansUnavailableNotBroken() {
        val vm = PaywallViewModel(FakeBilling(PurchaseOutcome.Success, emptyList()), null) { _, _ -> }
        assertThat(vm.state.value.unavailable).isTrue()
    }
}
