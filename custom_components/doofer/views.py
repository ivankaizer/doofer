"""The icons of the window switcher, over Home Assistant's HTTP API.

An icon is a PNG the agent published under the start of its SHA-256, so a
URL always names the same picture and can be cached for long. Reading one
needs Home Assistant's authentication, like every /api path.
"""

from __future__ import annotations

from aiohttp import web

from homeassistant.components.http import HomeAssistantView
from homeassistant.core import HomeAssistant

from .const import DOMAIN, ICON_URL
from .hub import ICON_RE, ID_RE


class IconView(HomeAssistantView):
    """GET /api/doofer/icons/<computer>/<icon>: the PNG."""

    url = ICON_URL.format(computer="{computer}", icon="{icon}")
    name = "api:doofer:icon"
    requires_auth = True

    def __init__(self, hass: HomeAssistant) -> None:
        self.hass = hass

    async def get(self, request: web.Request, computer: str, icon: str) -> web.Response:
        hub = self.hass.data.get(DOMAIN, {}).get("hub")
        c = hub.computers.get(computer) if hub and ID_RE.match(computer) and ICON_RE.match(icon) else None
        png = c.icons.get(icon) if c else None
        if png is None:
            return web.Response(status=404)
        return web.Response(body=png, content_type="image/png", headers={"Cache-Control": "private, max-age=86400, immutable"})
