package com.example.squelch.ui.screens.paywall

import android.app.Activity
import androidx.lifecycle.ViewModel
import androidx.lifecycle.viewModelScope
import com.example.squelch.billing.Billing
import com.example.squelch.billing.PurchaseOutcome
import com.example.squelch.domain.PaywallRules
import com.example.squelch.domain.Plan
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.asStateFlow
import kotlinx.coroutines.flow.update
import kotlinx.coroutines.launch

data class PaywallState(
    val loading: Boolean = true,
    val plans: List<Plan> = emptyList(),
    val selectedId: String? = null,
    val purchasing: Boolean = false,
    val restoring: Boolean = false,
    /** The store's message after a failed purchase/restore; shown in a caption box with Retry. */
    val failure: String? = null,
    val success: Boolean = false,
    val unavailable: Boolean = false,
) {
    val selected: Plan? get() = plans.firstOrNull { it.id == selectedId }
}

/**
 * Paywall logic (BUSINESS_LOGIC §6): plans from the store in local currency, annual preselected, no weekly
 * plan, price + trial timeline before any purchase sheet, cancel is not a failure.
 */
class PaywallViewModel(
    private val billing: Billing,
    private val offeringId: String?,
    private val onPurchased: (trialDays: Int, priceFormatted: String?) -> Unit,
) : ViewModel() {
    private val _state = MutableStateFlow(PaywallState())
    val state: StateFlow<PaywallState> = _state.asStateFlow()

    init {
        load()
    }

    fun load() = viewModelScope.launch {
        _state.update { it.copy(loading = true, failure = null) }
        val plans = runCatching { PaywallRules.visiblePlans(billing.plans(offeringId)) }.getOrDefault(emptyList())
        _state.update {
            it.copy(
                loading = false,
                plans = plans,
                selectedId = PaywallRules.preselected(plans)?.id,
                unavailable = plans.isEmpty(),
            )
        }
    }

    fun select(id: String) = _state.update { it.copy(selectedId = id, failure = null) }

    fun purchase(activity: Activity) {
        val plan = state.value.selected ?: return
        if (state.value.purchasing) return
        _state.update { it.copy(purchasing = true, failure = null) }
        viewModelScope.launch {
            when (val r = billing.purchase(activity, plan.id)) {
                PurchaseOutcome.Success -> {
                    onPurchased(plan.trialDays, plan.priceFormatted)
                    _state.update { it.copy(purchasing = false, success = true) }
                }
                PurchaseOutcome.Cancelled -> _state.update { it.copy(purchasing = false) }
                is PurchaseOutcome.Failed -> _state.update { it.copy(purchasing = false, failure = r.message) }
            }
        }
    }

    fun restore() {
        if (state.value.restoring) return
        _state.update { it.copy(restoring = true, failure = null) }
        viewModelScope.launch {
            when (val r = billing.restore()) {
                PurchaseOutcome.Success -> {
                    if (billing.state.value.active) {
                        onPurchased(0, null)
                        _state.update { it.copy(restoring = false, success = true) }
                    } else {
                        _state.update { it.copy(restoring = false, failure = "No purchase found for this account.") }
                    }
                }
                PurchaseOutcome.Cancelled -> _state.update { it.copy(restoring = false) }
                is PurchaseOutcome.Failed -> _state.update { it.copy(restoring = false, failure = r.message) }
            }
        }
    }
}
