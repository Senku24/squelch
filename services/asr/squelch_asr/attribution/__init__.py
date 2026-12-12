"""Callsign-to-aircraft attribution (docs/BUSINESS_LOGIC.md §1.3). Never show a wrong highlight."""

from .scorer import (
    AttrContext,
    AttrParams,
    AttrResult,
    Candidate,
    PreviousTx,
    attribute,
    confusable,
    inherit,
    score_candidate,
)

__all__ = [
    "AttrContext",
    "AttrParams",
    "AttrResult",
    "Candidate",
    "PreviousTx",
    "attribute",
    "confusable",
    "inherit",
    "score_candidate",
]
