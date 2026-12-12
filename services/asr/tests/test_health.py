import threading

from squelch_asr.common.health import Health


def test_hung_check_times_out_and_is_not_ready():
    block = threading.Event()
    h = Health(timeout_s=0.1)
    h.add_check("ok", lambda: True)
    h.add_check("hung", lambda: block.wait(5))
    ok, checks = h.evaluate()
    block.set()
    assert not ok
    assert checks == {"ok": True, "hung": False}
    assert h.ready() == (ok, checks)  # served from cache


def test_raising_check_is_not_ready():
    h = Health(timeout_s=0.5)
    h.add_check("boom", lambda: 1 / 0)
    assert h.evaluate() == (False, {"boom": False})


def test_not_ready_before_first_evaluation():
    h = Health()
    assert h.ready() == (False, {})
