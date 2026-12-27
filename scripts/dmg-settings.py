"""Loaded by dmgbuild. Both paths are provided by scripts/dmg.sh."""
import os

app = defines["app"]
files = [app]
symlinks = {"Applications": "/Applications"}
icon_locations = {"MaaMac.app": (172, 200), "Applications": (468, 200)}
window_rect = ((160, 160), (640, 388))
default_view = "icon-view"
show_icon_preview = False
show_toolbar = False
show_status_bar = False
show_pathbar = False
show_sidebar = False
icon_size = 98
text_size = 13
background = defines["background"]
icon = os.path.join(app, "Contents", "Resources", "MaaMac.icns")
format = "UDZO"
