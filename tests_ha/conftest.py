"""Fixtures for the Doofer integration tests (pytest-homeassistant-custom-component)."""

import sys
from pathlib import Path

import pytest

# custom_components/ lives at the repository root.
sys.path.insert(0, str(Path(__file__).resolve().parent.parent))


@pytest.fixture(autouse=True)
def auto_enable_custom_integrations(enable_custom_integrations):
    """Let Home Assistant load custom_components/doofer."""
    return


if sys.platform == "win32":
    # Home Assistant's test harness is made for Linux. On Windows the event
    # loop needs a loopback socket pair of its own, which pytest-socket would
    # block, so sockets stay allowed there. CI runs these tests on Linux with
    # sockets blocked as usual.
    import pytest_socket

    pytest_socket.disable_socket = lambda *a, **k: None
    pytest_socket.socket_allow_hosts = lambda *a, **k: None
