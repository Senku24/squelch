"""Make `squelch_asr` and the local fakes importable from the repo root or services/asr."""

import sys
from pathlib import Path

HERE = Path(__file__).resolve().parent
ASR = HERE.parents[1]
for p in (ASR, HERE):
    if str(p) not in sys.path:
        sys.path.insert(0, str(p))
