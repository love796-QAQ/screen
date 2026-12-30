#!/usr/bin/env python3
"""Modern, self-contained settings windows for the screen kiosk."""

import os
import ipaddress
import re
import subprocess
import sys
import ctypes
import hashlib
import json
import threading
import time
import weakref
import uuid
from typing import NamedTuple
from urllib.parse import quote
from urllib.request import Request, urlopen
from urllib.error import HTTPError

import gi

gi.require_version("Gtk", "3.0")
gi.require_version("Gdk", "3.0")
gi.require_version("GdkX11", "3.0")
from gi.repository import Gdk, GdkX11, GdkPixbuf, Gio, GLib, Gtk, Pango


LOCK_SVG = '<svg xmlns="http://www.w3.org/2000/svg" width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="#748195" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round"><rect x="5" y="10" width="14" height="11" rx="2"/><path d="M8 10V7a4 4 0 0 1 8 0v3M12 14v3"/></svg>'

def wifi_lock_pixbuf():
    """Rasterize the shared 16px line lock without optional SVG loaders."""
    pixels = bytearray()
    for y in range(16):
        for x in range(16):
            coverage = 0
            for sy in range(4):
                for sx in range(4):
                    px, py = x + (sx + .5) / 4, y + (sy + .5) / 4
                    qx, qy = abs(px - 8) - 10 / 3, abs(py - 31 / 3) - 7 / 3
                    body = (max(qx, 0) ** 2 + max(qy, 0) ** 2) ** .5 + min(max(qx, qy), 0) - 4 / 3
                    arc = abs(((px - 8) ** 2 + (py - 14 / 3) ** 2) ** .5 - 8 / 3) <= .6 and py <= 14 / 3
                    sides = 14 / 3 <= py <= 20 / 3 and min(abs(px - 16 / 3), abs(px - 32 / 3)) <= .6
                    keyhole = abs(px - 8) <= .6 and 28 / 3 <= py <= 34 / 3
                    coverage += abs(body) <= .6 or arc or sides or keyhole
            pixels.extend((116, 129, 149, round(coverage * 255 / 16)))
    return GdkPixbuf.Pixbuf.new_from_bytes(GLib.Bytes.new(bytes(pixels)), GdkPixbuf.Colorspace.RGB, True, 8, 16, 16, 64)


CARD_ICON_SVGS = {
    "brand": '<svg xmlns="http://www.w3.org/2000/svg" width="24" height="24" viewBox="0 0 24 24" fill="none" stroke="{color}" stroke-width="1.9" stroke-linecap="round" stroke-linejoin="round"><rect x="3" y="4" width="18" height="12" rx="2"/><path d="M8 20h8M12 16v4"/></svg>',
    "status": '<svg xmlns="http://www.w3.org/2000/svg" width="24" height="24" viewBox="0 0 24 24" fill="none" stroke="{color}" stroke-width="1.9" stroke-linecap="round" stroke-linejoin="round"><polyline points="22 12 18 12 15 20 9 4 6 12 2 12"/></svg>',
    "wifi": '<svg xmlns="http://www.w3.org/2000/svg" width="24" height="24" viewBox="0 0 24 24" fill="none" stroke="{color}" stroke-width="1.9" stroke-linecap="round" stroke-linejoin="round"><path d="M2 8.8a16 16 0 0 1 20 0"/><path d="M5.5 12.6a11 11 0 0 1 13 0"/><path d="M9 16.4a6 6 0 0 1 6 0"/><circle cx="12" cy="19.5" r="1"/></svg>',
    "ethernet": '<svg xmlns="http://www.w3.org/2000/svg" width="24" height="24" viewBox="0 0 24 24" fill="none" stroke="{color}" stroke-width="1.9" stroke-linecap="round" stroke-linejoin="round"><rect x="8" y="3" width="8" height="6" rx="1"/><path d="M12 9v5M5 14h14M5 14v3M12 14v3M19 14v3"/><rect x="3" y="17" width="4" height="4" rx="0.5"/><rect x="10" y="17" width="4" height="4" rx="0.5"/><rect x="17" y="17" width="4" height="4" rx="0.5"/></svg>',
    "hotspot": '<svg xmlns="http://www.w3.org/2000/svg" width="24" height="24" viewBox="0 0 24 24" fill="none" stroke="{color}" stroke-width="1.9" stroke-linecap="round" stroke-linejoin="round"><circle cx="12" cy="11" r="2"/><path d="M8.5 7.5a5 5 0 0 0 0 7"/><path d="M15.5 7.5a5 5 0 0 1 0 7"/><path d="M5.5 4.5a9.2 9.2 0 0 0 0 13"/><path d="M18.5 4.5a9.2 9.2 0 0 1 0 13"/><path d="M12 13v8M9 21h6"/></svg>',
    "update": '<svg xmlns="http://www.w3.org/2000/svg" width="24" height="24" viewBox="0 0 24 24" fill="none" stroke="{color}" stroke-width="1.9" stroke-linecap="round" stroke-linejoin="round"><circle cx="12" cy="12" r="9"/><path d="M12 16V8"/><polyline points="8.5 11.5 12 8 15.5 11.5"/></svg>',
    "platform": '<svg xmlns="http://www.w3.org/2000/svg" width="24" height="24" viewBox="0 0 24 24" fill="none" stroke="{color}" stroke-width="1.9" stroke-linecap="round" stroke-linejoin="round"><path d="M17 3l4 4-4 4"/><path d="M21 7H7"/><path d="M7 21l-4-4 4-4"/><path d="M3 17h14"/></svg>',
    "browser": '<svg xmlns="http://www.w3.org/2000/svg" width="24" height="24" viewBox="0 0 24 24" fill="none" stroke="{color}" stroke-width="1.9" stroke-linecap="round" stroke-linejoin="round"><path d="M21 12a9 9 0 1 1-2.64-6.36"/><polyline points="21 3 21 9 15 9"/></svg>',
    "info": '<svg xmlns="http://www.w3.org/2000/svg" width="24" height="24" viewBox="0 0 24 24" fill="none" stroke="{color}" stroke-width="1.9" stroke-linecap="round" stroke-linejoin="round"><circle cx="12" cy="12" r="9"/><path d="M12 11v5"/><circle cx="12" cy="7.5" r="0.8"/></svg>',
}

ICON_COLOR_HEX = {
    "": "#0066cc",
    "green": "#047857",
    "amber": "#b45309",
    "violet": "#6d28d9",
}


def make_icon_widget(name, color_hex, fallback_glyph, size=20, color_class=""):
    """Render a crisp inline SVG icon via GdkPixbuf, falling back cleanly to a label."""
    template = CARD_ICON_SVGS.get(name)
    if template:
        loader = None
        try:
            svg_bytes = template.format(color=color_hex).encode("utf-8")
            loader = GdkPixbuf.PixbufLoader.new_with_type("svg")
            loader.set_size(size, size)
            loader.write(svg_bytes)
            loader.close()
            pixbuf = loader.get_pixbuf()
            loader = None
            if pixbuf is not None:
                image = Gtk.Image.new_from_pixbuf(pixbuf)
                image.set_halign(Gtk.Align.CENTER)
                image.set_valign(Gtk.Align.CENTER)
                return image
        except Exception:
            pass
        finally:
            if loader is not None:
                try:
                    loader.close()
                except Exception:
                    pass
    label = Gtk.Label(label=fallback_glyph)
    label.get_style_context().add_class("glyph")
    if color_class:
        label.get_style_context().add_class(color_class)
    return label


def read_local_system_version():
    """Fast, non-blocking read of the kiosk version string for the sidebar footer."""
    try:
        with open("/var/lib/screen-kiosk/version", encoding="utf-8") as source:
            raw = source.readline().strip()
        if raw:
            stripped = raw.lstrip("v")
            if stripped:
                return "v" + stripped
    except OSError:
        pass
    return ""


CSS = b"""
* {
  font-family: "Noto Sans CJK SC", "Noto Sans", sans-serif;
}
button {
  background-image: none;
  background-color: #f5f5f7;
  color: #111113;
  border: 1px solid #e2e4e9;
  border-radius: 10px;
  padding: 7px 13px;
  min-height: 30px;
  box-shadow: none;
  font-weight: 600;
}
button:hover, button:focus { background-color: #eaeaef; border-color: #cfd3dc; }
button:disabled { background-image: none; background-color: #f5f5f7; color: #a1a1aa; border-color: #eceef2; }
/* Keep focus feedback in the control's background or border. GTK's theme
 * also draws a dotted outline on plain buttons and compound form controls. */
button:focus, combobox:focus, entry:focus, radiobutton:focus, menuitem:focus {
  outline: none;
  outline-width: 0;
  box-shadow: none;
}
radiobutton:focus {
  background-color: #ebf3ff;
  border-radius: 8px;
}
window, window.settings-window, window.dialog-window {
  /* The X11 Shape mask below removes the outside pixels. Keep the GTK
     drawable opaque so anti-aliased CSS corners blend with the panel instead
     of the black root background on an uncomposited Openbox session. */
  background-color: #f5f5f7;
  background-image: none;
}
.panel {
  background-color: #f5f5f7;
  border: 1px solid #e2e4e9;
  border-radius: 26px;
  padding: 28px 32px 22px;
}
.settings-page, .settings-route, .settings-route viewport {
  background-color: #f5f5f7;
}
.settings-page .panel, .settings-page .dialog-panel {
  background-color: #ffffff;
  border: 1px solid #e6e8ed;
  border-radius: 18px;
  padding: 20px 24px;
}
.settings-nav {
  background-image: none;
  background-color: transparent;
  color: #52525b;
  border: 1px solid transparent;
  box-shadow: none;
  border-radius: 11px;
  padding: 12px 12px;
  font-size: 14px;
  font-weight: 600;
}
.settings-nav:hover, .settings-nav:focus {
  background-color: #eceef2;
  color: #111113;
}
.settings-nav.nav-active {
  background-color: #e8f1fd;
  border-color: #c5dcf8;
  color: #0071e3;
  font-weight: 700;
}
.settings-nav.nav-active:focus {
  background-color: #d8e8fc;
}
.back-link {
  background-image: none;
  background-color: #ffffff;
  border: 1px solid #e2e4e9;
  border-radius: 10px;
  color: #111113;
  padding: 5px 10px;
  min-height: 28px;
  font-size: 12px;
  font-weight: 600;
}
.back-link:hover, .back-link:focus { background-color: #eaeaef; border-color: #cfd3dc; }
.settings-shell { padding: 18px 20px; }
.settings-shell .icon-badge { min-width: 38px; min-height: 38px; border-radius: 12px; }
.settings-shell .glyph { font-size: 18px; }
.settings-shell .option-content { padding: 14px; }
.eyebrow {
  color: #71717a;
  font-size: 11px;
  font-weight: 700;
}
.title {
  color: #111113;
  font-size: 26px;
  font-weight: 700;
}
.subtitle {
  color: #71717a;
  font-size: 13px;
}
.card {
  min-height: 112px;
  padding: 0;
  border: 1px solid #e6e8ed;
  border-radius: 16px;
  background-image: none;
  background-color: #ffffff;
  color: #111113;
}
.card:hover, .card:focus {
  border-color: #9ec5f5;
  background-color: #fafcff;
}
.card:active {
  background-color: #f0f6ff;
}
.card-content {
  padding: 18px 20px;
}
.card-title {
  color: #111113;
  font-size: 16px;
  font-weight: 600;
}
.card-text {
  color: #71717a;
  font-size: 12px;
}
.icon-badge {
  min-width: 44px;
  min-height: 44px;
  border-radius: 13px;
  background-color: #ebf3ff;
}
.glyph {
  color: #0071e3;
  font-size: 21px;
  font-weight: 600;
}
.icon-badge.green { background-color: #e6f6ef; }
.glyph.green { color: #047857; }
.icon-badge.amber { background-color: #fef3dc; }
.glyph.amber { color: #b45309; }
.icon-badge.violet { background-color: #f0ecfe; }
.glyph.violet { color: #6d28d9; }
.footer {
  border-top: 1px solid #e6e8ed;
  padding-top: 16px;
}
.hint {
  color: #71717a;
  font-size: 12px;
}
.close-button, .secondary-button, .dialog-ok, .primary-button {
  min-width: 72px;
  min-height: 30px;
  padding: 6px 14px;
  border: 1px solid transparent;
  border-radius: 10px;
  background-image: none;
  font-size: 13px;
  font-weight: 600;
}
.close-button, .secondary-button {
  border-color: #e2e4e9;
  background-color: #f5f5f7;
  color: #111113;
}
.close-button:hover, .close-button:focus,
.secondary-button:hover, .secondary-button:focus {
  border-color: #cfd3dc;
  background-color: #eaeaef;
}
.dialog-panel {
  background-color: #ffffff;
  border: 1px solid #e6e8ed;
  border-radius: 18px;
  padding: 24px;
}
.dialog-title {
  color: #111113;
  font-size: 19px;
  font-weight: 700;
}
.dialog-text {
  color: #52525b;
  font-size: 13px;
}
.dialog-ok, .primary-button {
  background-color: #111113;
  color: #ffffff;
  border-color: #111113;
}
.dialog-ok:hover, .dialog-ok:focus,
.primary-button:hover, .primary-button:focus {
  background-color: #27272a;
  border-color: #27272a;
}
.network-scroll {
  background-color: transparent;
  border: 0;
}
.wifi-action {
  min-width: 0;
  min-height: 30px;
  padding: 5px 11px;
  border: 1px solid #e2e4e9;
  border-radius: 10px;
  background-image: none;
  background-color: #ffffff;
  color: #111113;
  font-size: 12px;
  font-weight: 600;
}
.wifi-action:hover, .wifi-action:focus { background-color: #eaeaef; border-color: #cfd3dc; }
.update-install { background-color: #111113; color: #ffffff; border-color: #111113; }
.update-install:hover { background-color: #27272a; color: #ffffff; }
.update-install:disabled { background-color: #ededf0; color: #a1a1aa; border-color: #e6e8ed; }
progressbar trough { min-height: 7px; background-color: #eaeaef; background-image: none; border: 0; border-radius: 4px; }
progressbar progress { min-height: 7px; background-color: #0071e3; background-image: none; border: 0; border-radius: 4px; }
.wifi-action:disabled {
  background-color: #f5f5f7;
  background-image: none;
  color: #a1a1aa;
  border-color: #eceef2;
  box-shadow: none;
}
.wifi-row {
  padding: 9px 11px;
  border: 1px solid #e6e8ed;
  border-radius: 12px;
  background-color: #f5f5f7;
}
.wifi-row.selected {
  border-color: #0071e3;
  background-color: #ebf3ff;
}
.wifi-current {
  min-height: 42px;
  padding: 0 12px;
  border: 1px solid #c5dcf8;
  border-radius: 12px;
  background-color: #ebf3ff;
  color: #111113;
  font-size: 13px;
  font-weight: 600;
}
.wifi-status {
  min-height: 16px;
  margin-top: 8px;
  color: #71717a;
  font-size: 12px;
}
.wifi-nearby-row {
  min-height: 42px;
  padding: 0 12px;
  border: 1px solid #e6e8ed;
  border-radius: 12px;
  background-image: none;
  background-color: #f5f5f7;
}
.wifi-nearby-row:hover, .wifi-nearby-row:focus { background-color: #eceef2; border-color: #cfd3dc; }
.wifi-nearby-row.selected {
  border-color: #0071e3;
  background-color: #ebf3ff;
}
.wifi-inline-editor {
  padding: 10px 12px;
  border: 1px solid #c5dcf8;
  border-radius: 12px;
  background-color: #f5f9ff;
}
.network-card {
  padding: 14px 16px;
  border: 1px solid #e6e8ed;
  border-radius: 14px;
  background-color: #f5f5f7;
}
.network-name {
  color: #111113;
  font-size: 14px;
  font-weight: 700;
}
.network-meta {
  color: #71717a;
  font-size: 12px;
}
.network-key {
  color: #71717a;
  font-size: 12px;
}
.network-value {
  color: #111113;
  font-size: 13px;
}
.network-note {
  color: #71717a;
  font-size: 12px;
}
.network-empty {
  color: #52525b;
  font-size: 13px;
  padding: 24px 8px;
}
.form-label {
  color: #52525b;
  font-size: 13px;
  font-weight: 600;
}
.form-entry {
  min-height: 40px;
  padding: 7px 12px;
  border: 1px solid #d4d6dc;
  border-radius: 10px;
  background-color: #ffffff;
  color: #111113;
  caret-color: #0071e3;
}
.form-entry:focus {
  border-color: #0071e3;
}
.wifi-password-entry {
  min-height: 28px;
  padding-top: 5px;
  padding-bottom: 5px;
}
.network-method {
  min-height: 40px;
  background-image: none;
  background-color: transparent;
  border: 0;
}
.network-method button {
  min-height: 40px;
  border: 1px solid #d4d6dc;
  border-radius: 10px;
  background-image: none;
  background-color: #ffffff;
  color: #111113;
}
.network-method button box {
  border: 0;
  background: transparent;
}
.network-method button:hover,
.network-method button:focus {
  background-color: #f5f5f7;
  border-color: #0071e3;
}
.network-method arrow {
  color: #71717a;
}
menu,
menu menuitem {
  border-radius: 10px;
}
menu {
  padding: 5px;
  background-color: #ffffff;
  border: 1px solid #e2e4e9;
}
menu menuitem {
  min-height: 34px;
  padding: 5px 10px;
}
menu menuitem:hover,
menu menuitem:focus,
menu menuitem:selected {
  background-color: #ebf3ff;
  color: #111113;
}
menu menuitem label,
combobox cellview:selected {
  color: #111113;
}
.error-text {
  color: #be123c;
  font-size: 13px;
}
.option-card, .network-row {
  min-height: 82px;
  padding: 0;
  border: 1px solid #e6e8ed;
  border-radius: 16px;
  background-image: none;
  background-color: #f5f5f7;
  color: #111113;
}
.option-card:hover, .option-card:focus, .network-row:hover, .network-row:focus {
  border-color: #9ec5f5;
  background-color: #eef5ff;
}
.option-content {
  padding: 15px 17px;
}
.option-title {
  color: #111113;
  font-size: 14px;
  font-weight: 600;
}
.option-text {
  color: #71717a;
  font-size: 12px;
}
.brand-mark {
  min-width: 30px;
  min-height: 30px;
  border-radius: 9px;
  background-color: #111113;
  color: #ffffff;
}
.brand-mark .glyph {
  color: #ffffff;
  font-size: 14px;
}
.sidebar-version {
  color: #71717a;
  font-size: 11px;
  padding: 8px 6px 2px;
  border-top: 1px solid #e6e8ed;
}
.sidebar-version-sub {
  color: #71717a;
  font-size: 11px;
  padding: 0 6px 2px;
}
.header-ip-pill {
  color: #111113;
  background-color: #ffffff;
  border: 1px solid #e2e4e9;
  border-radius: 999px;
  padding: 3px 10px;
  font-size: 11px;
  font-weight: 600;
}
.card-status-pill {
  font-size: 11px;
  font-weight: 600;
  border-radius: 999px;
  padding: 2px 8px;
  margin-top: 2px;
}
.card-status-pill.ok {
  background-color: #e6f6ef;
  color: #047857;
}
.card-status-pill.warn {
  background-color: #fef3dc;
  color: #b45309;
}
.card-status-pill.neutral {
  background-color: #eceef2;
  color: #52525b;
}
"""

def apply_css():
    provider = Gtk.CssProvider()
    provider.load_from_data(CSS)
    Gtk.StyleContext.add_provider_for_screen(
        Gdk.Screen.get_default(), provider, Gtk.STYLE_PROVIDER_PRIORITY_APPLICATION + 400
    )


_X11 = None
_XEXT = None
_INPUT_SHIELD = None


class _XSetWindowAttributes(ctypes.Structure):
    """Subset of XSetWindowAttributes needed for an invisible input shield."""
    _fields_ = [
        ("background_pixmap", ctypes.c_ulong), ("background_pixel", ctypes.c_ulong),
        ("border_pixmap", ctypes.c_ulong), ("border_pixel", ctypes.c_ulong),
        ("bit_gravity", ctypes.c_int), ("win_gravity", ctypes.c_int),
        ("backing_store", ctypes.c_int), ("backing_planes", ctypes.c_ulong),
        ("backing_pixel", ctypes.c_ulong), ("save_under", ctypes.c_int),
        ("event_mask", ctypes.c_long), ("do_not_propagate_mask", ctypes.c_long),
        ("override_redirect", ctypes.c_int), ("colormap", ctypes.c_ulong),
        ("cursor", ctypes.c_ulong),
    ]


class _XWindowChanges(ctypes.Structure):
    _fields_ = [
        ("x", ctypes.c_int), ("y", ctypes.c_int),
        ("width", ctypes.c_int), ("height", ctypes.c_int),
        ("border_width", ctypes.c_int), ("sibling", ctypes.c_ulong),
        ("stack_mode", ctypes.c_int),
    ]


class _XPropertyEvent(ctypes.Structure):
    _fields_ = [
        ("type", ctypes.c_int), ("serial", ctypes.c_ulong),
        ("send_event", ctypes.c_int), ("display", ctypes.c_void_p),
        ("window", ctypes.c_ulong), ("atom", ctypes.c_ulong),
        ("time", ctypes.c_ulong), ("state", ctypes.c_int),
    ]


class _XEvent(ctypes.Union):
    _fields_ = [("property", _XPropertyEvent), ("padding", ctypes.c_long * 24)]


class _KioskInputShield:
    """A transparent X11 InputOnly window that absorbs clicks behind settings."""

    # Xlib constants.  Keeping these local avoids an additional Python/X11
    # dependency in the image.
    _INPUT_ONLY = 2
    _CW_OVERRIDE_REDIRECT = 1 << 9
    _CW_EVENT_MASK = 1 << 11
    _BUTTON_PRESS_MASK = 1 << 2
    _BUTTON_RELEASE_MASK = 1 << 3
    _CW_SIBLING = 1 << 5
    _CW_STACK_MODE = 1 << 6
    _BELOW = 1
    _PROPERTY_CHANGE_MASK = 1 << 22
    _PROPERTY_NOTIFY = 28

    def __init__(self):
        self.display = None
        self.window = 0
        self.root = 0
        self.stack_atom = 0
        self.active_window = None
        self.watch = None
        self.channel = None

    def ensure(self):
        if self.window:
            return True
        try:
            x11, _ = _load_x11()
            display_name = _x_display_name()
            self.display = x11.XOpenDisplay(display_name)
            if not self.display:
                return False
            root = x11.XDefaultRootWindow(self.display)
            screen = Gdk.Screen.get_default()
            attributes = _XSetWindowAttributes()
            attributes.override_redirect = 1
            attributes.event_mask = self._BUTTON_PRESS_MASK | self._BUTTON_RELEASE_MASK
            self.window = x11.XCreateWindow(
                self.display, root, 0, 0, screen.get_width() * screen.get_root_window().get_scale_factor(),
                screen.get_height() * screen.get_root_window().get_scale_factor(),
                0, 0, self._INPUT_ONLY, None,
                self._CW_OVERRIDE_REDIRECT | self._CW_EVENT_MASK, ctypes.byref(attributes),
            )
            if not self.window:
                x11.XCloseDisplay(self.display)
                self.display = None
                return False
            self.root = root
            self.stack_atom = x11.XInternAtom(
                self.display, b"_NET_CLIENT_LIST_STACKING", False
            )
            x11.XSelectInput(self.display, root, self._PROPERTY_CHANGE_MASK)
            self.channel = GLib.IOChannel.unix_new(x11.XConnectionNumber(self.display))
            self.watch = GLib.io_add_watch(
                self.channel, GLib.PRIORITY_DEFAULT, GLib.IOCondition.IN,
                self._on_x_event,
            )
            # Map before raising the visible settings panel.  The shield is
            # therefore above Chromium but below every settings window.
            x11.XMapRaised(self.display, self.window)
            x11.XFlush(self.display)
            return True
        except (OSError, RuntimeError, TypeError, AttributeError):
            self.close()
            return False

    def close(self):
        if self.watch is not None:
            GLib.source_remove(self.watch)
            self.watch = None
        self.channel = None
        if self.display:
            try:
                if self.window:
                    _load_x11()[0].XDestroyWindow(self.display, self.window)
                _load_x11()[0].XCloseDisplay(self.display)
            except (OSError, RuntimeError, TypeError):
                pass
        self.display = None
        self.window = 0
        self.root = 0
        self.stack_atom = 0
        self.active_window = None

    def _on_x_event(self, _channel, _condition):
        """Restack only after Openbox reports its completed stacking update."""
        should_restack = False
        x11, _ = _load_x11()
        event = _XEvent()
        while self.display and x11.XPending(self.display):
            x11.XNextEvent(self.display, ctypes.byref(event))
            if (event.property.type == self._PROPERTY_NOTIFY and
                    event.property.window == self.root and
                    event.property.atom == self.stack_atom):
                should_restack = True
        if should_restack:
            self.place_active_below()
        return bool(self.display)

    def place_active_below(self):
        window = self.active_window() if self.active_window else None
        if window is not None and window.get_visible():
            self.place_below(window)

    def place_below(self, visible_window):
        """Keep the click shield directly below the active GTK window.

        An InputOnly root child mapped above Chromium also sits above ordinary
        GTK windows unless it is explicitly restacked.  Put it immediately
        below the visible panel so the panel (and GTK popup windows it opens)
        remains interactive while background Chromium clicks are absorbed.
        """
        if not self.display or not self.window:
            return
        self.active_window = weakref.ref(visible_window)
        try:
            gdk_window = visible_window.get_window()
            if gdk_window is None:
                return
            # Openbox reparents the GTK client into a frame. The shield is a
            # root child, therefore XConfigureWindow requires that frame (not
            # the client) as its sibling or X returns BadMatch.
            sibling = _root_child_window(
                self.display, GdkX11.X11Window.get_xid(gdk_window)
            )
            if not sibling:
                return
            changes = _XWindowChanges(sibling=sibling, stack_mode=self._BELOW)
            x11, _ = _load_x11()
            x11.XConfigureWindow(
                self.display, self.window,
                self._CW_SIBLING | self._CW_STACK_MODE, ctypes.byref(changes),
            )
            x11.XFlush(self.display)
        except (OSError, RuntimeError, TypeError, AttributeError):
            return


_INPUT_SHIELD = _KioskInputShield()


def _x_display_name():
    """Return the active X display even when GDK omits its display name."""
    display = Gdk.Display.get_default()
    name = display.get_name() if display is not None else None
    return (name or os.environ.get("DISPLAY", ":0")).encode()


def _load_x11():
    """Load and configure the small X11 API surface used by this module."""
    global _X11, _XEXT
    if _X11 is None:
        _X11 = ctypes.CDLL("libX11.so.6")
        _X11.XOpenDisplay.argtypes = [ctypes.c_char_p]
        _X11.XOpenDisplay.restype = ctypes.c_void_p
        _X11.XCloseDisplay.argtypes = [ctypes.c_void_p]
        _X11.XCreatePixmap.argtypes = [
            ctypes.c_void_p,
            ctypes.c_ulong,
            ctypes.c_uint,
            ctypes.c_uint,
            ctypes.c_uint,
        ]
        _X11.XCreatePixmap.restype = ctypes.c_ulong
        _X11.XFreePixmap.argtypes = [ctypes.c_void_p, ctypes.c_ulong]
        _X11.XCreateGC.argtypes = [
            ctypes.c_void_p,
            ctypes.c_ulong,
            ctypes.c_ulong,
            ctypes.c_void_p,
        ]
        _X11.XCreateGC.restype = ctypes.c_void_p
        _X11.XFreeGC.argtypes = [ctypes.c_void_p, ctypes.c_void_p]
        _X11.XSetForeground.argtypes = [
            ctypes.c_void_p,
            ctypes.c_void_p,
            ctypes.c_ulong,
        ]
        _X11.XFillRectangle.argtypes = [
            ctypes.c_void_p,
            ctypes.c_ulong,
            ctypes.c_void_p,
            ctypes.c_int,
            ctypes.c_int,
            ctypes.c_uint,
            ctypes.c_uint,
        ]
        _X11.XFillArc.argtypes = [
            ctypes.c_void_p,
            ctypes.c_ulong,
            ctypes.c_void_p,
            ctypes.c_int,
            ctypes.c_int,
            ctypes.c_uint,
            ctypes.c_uint,
            ctypes.c_int,
            ctypes.c_int,
        ]
        _X11.XRaiseWindow.argtypes = [ctypes.c_void_p, ctypes.c_ulong]
        _X11.XDefaultRootWindow.argtypes = [ctypes.c_void_p]
        _X11.XDefaultRootWindow.restype = ctypes.c_ulong
        _X11.XCreateWindow.argtypes = [
            ctypes.c_void_p, ctypes.c_ulong, ctypes.c_int, ctypes.c_int,
            ctypes.c_uint, ctypes.c_uint, ctypes.c_uint, ctypes.c_int,
            ctypes.c_uint, ctypes.c_void_p, ctypes.c_ulong, ctypes.c_void_p,
        ]
        _X11.XCreateWindow.restype = ctypes.c_ulong
        _X11.XMapRaised.argtypes = [ctypes.c_void_p, ctypes.c_ulong]
        _X11.XConfigureWindow.argtypes = [ctypes.c_void_p, ctypes.c_ulong, ctypes.c_uint, ctypes.c_void_p]
        _X11.XInternAtom.argtypes = [ctypes.c_void_p, ctypes.c_char_p, ctypes.c_int]
        _X11.XInternAtom.restype = ctypes.c_ulong
        _X11.XSelectInput.argtypes = [ctypes.c_void_p, ctypes.c_ulong, ctypes.c_long]
        _X11.XConnectionNumber.argtypes = [ctypes.c_void_p]
        _X11.XConnectionNumber.restype = ctypes.c_int
        _X11.XPending.argtypes = [ctypes.c_void_p]
        _X11.XPending.restype = ctypes.c_int
        _X11.XNextEvent.argtypes = [ctypes.c_void_p, ctypes.c_void_p]
        _X11.XQueryTree.argtypes = [
            ctypes.c_void_p, ctypes.c_ulong, ctypes.POINTER(ctypes.c_ulong),
            ctypes.POINTER(ctypes.c_ulong), ctypes.POINTER(ctypes.POINTER(ctypes.c_ulong)),
            ctypes.POINTER(ctypes.c_uint),
        ]
        _X11.XQueryTree.restype = ctypes.c_int
        _X11.XFree.argtypes = [ctypes.c_void_p]
        _X11.XDestroyWindow.argtypes = [ctypes.c_void_p, ctypes.c_ulong]
        _X11.XFlush.argtypes = [ctypes.c_void_p]
    if _XEXT is None:
        _XEXT = ctypes.CDLL("libXext.so.6")
        _XEXT.XShapeCombineMask.argtypes = [
            ctypes.c_void_p,
            ctypes.c_ulong,
            ctypes.c_int,
            ctypes.c_int,
            ctypes.c_int,
            ctypes.c_ulong,
            ctypes.c_int,
        ]
    return _X11, _XEXT


def _root_child_window(display, xid):
    """Return the Openbox frame which is a direct child of the X root."""
    x11, _ = _load_x11()
    root = x11.XDefaultRootWindow(display)
    current = xid
    while current and current != root:
        query_root = ctypes.c_ulong()
        parent = ctypes.c_ulong()
        children = ctypes.POINTER(ctypes.c_ulong)()
        count = ctypes.c_uint()
        if not x11.XQueryTree(
            display, current, ctypes.byref(query_root), ctypes.byref(parent),
            ctypes.byref(children), ctypes.byref(count),
        ):
            return 0
        if children:
            x11.XFree(children)
        if parent.value == root:
            return current
        current = parent.value
    return 0


def apply_rounded_shape(window, radius, inset):
    if not isinstance(window, Gtk.Window):
        return
    """Clip the X11 window itself to the panel's rounded rectangle.

    Openbox runs without a compositor on the kiosk, so a transparent GTK
    window would otherwise show as a black or square rectangle. The X Shape
    extension removes those pixels at the server level and leaves only the
    visible rounded panel.
    """
    try:
        x11, xext = _load_x11()
        display_name = _x_display_name()
        display = x11.XOpenDisplay(display_name)
        if not display:
            return
        try:
            gdk_window = window.get_window()
            xid = GdkX11.X11Window.get_xid(gdk_window)
            allocation = window.get_allocation()
            scale = window.get_scale_factor()
            width, height = allocation.width * scale, allocation.height * scale
            radius, inset = radius * scale, inset * scale
            if width <= 0 or height <= 0:
                return
            left, top = max(0, inset), max(0, inset)
            right, bottom = min(width, width - inset), min(height, height - inset)
            box_width, box_height = right - left, bottom - top
            corner = max(1, min(radius, box_width // 2, box_height // 2))
            mask = x11.XCreatePixmap(display, xid, width, height, 1)
            gc = x11.XCreateGC(display, mask, 0, None)
            if not mask or not gc:
                return
            try:
                # Clear the 1-bit mask, then paint the rounded rectangle.
                x11.XSetForeground(display, gc, 0)
                x11.XFillRectangle(display, mask, gc, 0, 0, width, height)
                x11.XSetForeground(display, gc, 1)
                x11.XFillRectangle(display, mask, gc, left + corner, top, box_width - 2 * corner, box_height)
                x11.XFillRectangle(display, mask, gc, left, top + corner, box_width, box_height - 2 * corner)
                extent = 2 * corner
                for x, y, angle in (
                    (left, top, 90),
                    (right - extent, top, 0),
                    (left, bottom - extent, 180),
                    (right - extent, bottom - extent, 270),
                ):
                    x11.XFillArc(display, mask, gc, x, y, extent, extent, angle * 64, 90 * 64)
                # ShapeBounding=0, ShapeSet=0.
                xext.XShapeCombineMask(display, xid, 0, 0, 0, mask, 0)
                x11.XFlush(display)
            finally:
                x11.XFreeGC(display, gc)
                x11.XFreePixmap(display, mask)
        finally:
            x11.XCloseDisplay(display)
    except (OSError, RuntimeError, TypeError):
        # Keep the UI usable on non-X11 systems; the normal GTK background is
        # restored only when the shape extension cannot be used.
        return


def make_rounded_window(window, radius=20, inset=0):
    if not isinstance(window, Gtk.Window):
        return
    # Use the normal opaque X visual.  Selecting an RGBA visual here makes an
    # uncomposited Openbox desktop paint the anti-aliased corner pixels against
    # the X root's black background, which is the dark fringe seen on the
    # lower-right corner.  X Shape still removes the outside of the rounded
    # rectangle, so no square background is exposed.
    visual = window.get_screen().get_system_visual()
    if visual is not None:
        window.set_visual(visual)
    window.set_app_paintable(False)
    window.set_keep_above(True)

    def on_map(widget, _event):
        apply_rounded_shape(widget, radius, inset)
        # Keep-above is a persistent EWMH property.  Do not XRaise every
        # window from its map callback: doing that for a parent and modal child
        # makes Openbox visibly alternate between the two windows.
        widget.set_keep_above(True)
        return False

    def on_focus(widget, _event):
        widget.set_keep_above(True)
        return False

    window.connect("map-event", on_map)
    window.connect("focus-in-event", on_focus)


def raise_window_above(window):
    """Raise a mapped settings window without stealing keyboard focus.

    Openbox keeps a Chromium `--kiosk` window in its fullscreen layer.  The
    normal GTK keep-above hint is retained, but a direct XRaiseWindow call is
    also needed when Chromium remaps after a URL change; unlike `present()`,
    this does not reactivate or focus the settings window.
    """
    try:
        window.set_keep_above(True)
        gdk_window = window.get_window()
        if gdk_window is None:
            return
        x11, _ = _load_x11()
        display_name = _x_display_name()
        display = x11.XOpenDisplay(display_name)
        if not display:
            return
        try:
            xid = GdkX11.X11Window.get_xid(gdk_window)
            x11.XRaiseWindow(display, xid)
            x11.XFlush(display)
        finally:
            x11.XCloseDisplay(display)
    except (OSError, RuntimeError, TypeError, AttributeError):
        return


def present_window(window):
    """Focus the one existing settings window for this display session."""
    # Do not grab the pointer: GTK popup windows (notably ComboBox) are
    # separate X windows and a global grab prevents them receiving clicks.
    # The InputOnly shield absorbs only clicks that land outside settings.
    if isinstance(window, SettingsPage):
        window.present()
        return
    _INPUT_SHIELD.ensure()
    window.present()
    raise_window_above(window)
    # Flush GTK's map/present request now; Openbox's later stack completion is
    # observed through _NET_CLIENT_LIST_STACKING by the shield's X connection.
    Gdk.Display.get_default().flush()
    _INPUT_SHIELD.place_below(window)


def close_window(window, *_args):
    window.destroy()
    return True


SETTINGS_ACTION_GAP = 16


def pack_settings_actions(panel, row, *, at_end=False):
    # Include the container's own spacing so action rows have one consistent gap.
    row.set_margin_top(max(0, SETTINGS_ACTION_GAP - panel.get_spacing()))
    pack = panel.pack_end if at_end else panel.pack_start
    pack(row, False, False, 0)


def hide_empty_settings_label(label):
    label.set_no_show_all(True)
    label.set_visible(bool(label.get_text()))
    label.connect("notify::label", lambda widget, _prop: widget.set_visible(bool(widget.get_text())))


class SettingsPage(Gtk.Box):
    """A settings route: content belongs to the single Settings window."""
    scroll_page = True

    def __init__(self):
        super().__init__(orientation=Gtk.Orientation.VERTICAL)
        self.get_style_context().add_class("settings-page")
        self.route_parent = None
        self.host = None
        self.page_title = ""
        self._page_destroyed = False

    def set_title(self, title):
        self.page_title = title

    def set_transient_for(self, parent):
        self.route_parent = parent
        self.host = parent if isinstance(parent, Settings) else getattr(parent, 'host', None)

    def get_visible(self):
        if self._page_destroyed:
            return False
        if self.host is not None:
            return self.host.active_page() is self
        return Gtk.Widget.get_visible(self)

    def get_application(self):
        return self.host.get_application() if self.host is not None else None

    def get_title(self):
        return self.page_title

    def resize(self, *_args): pass
    def set_default(self, widget):
        widget.set_can_default(True)
        self.default_widget = widget

    def set_default_size(self, *_args): pass
    def set_position(self, *_args): pass
    def set_resizable(self, *_args): pass
    def set_decorated(self, *_args): pass
    def set_type_hint(self, *_args): pass
    def set_modal(self, *_args): pass
    def set_destroy_with_parent(self, *_args): pass

    def connect(self, signal, callback, *args):
        if signal == 'delete-event':
            return 0
        return super().connect(signal, callback, *args)

    def show_all(self):
        super().show_all()
        if self.host is not None:
            self.host.show_page(self)

    def present(self):
        if self.host is not None:
            self.host.show_page(self)

    def destroy(self):
        if self._page_destroyed:
            return
        self._page_destroyed = True
        host = self.host
        if host is not None:
            for page in list(reversed(host.pages)):
                if page.route_parent is self:
                    page.destroy()
        super().destroy()
        if host is not None:
            host.page_closed(self)


class InfoWindow(SettingsPage):
    def __init__(self, parent, title, text, error=False):
        super().__init__()
        self.set_title(title)
        self.set_default_size(500, 270)
        self.set_resizable(False)
        self.set_decorated(False)
        self.set_type_hint(Gdk.WindowTypeHint.DIALOG)
        self.set_transient_for(parent)
        # Avoid a GTK modal grab here.  The parent/child relationship and
        # explicit stacking are sufficient, while a modal grab can make
        # Openbox alternate focus between the two panels.
        self.set_modal(False)
        self.get_style_context().add_class("dialog-window")
        make_rounded_window(self, radius=20, inset=0)

        panel = Gtk.Box(orientation=Gtk.Orientation.VERTICAL, spacing=0)
        panel.get_style_context().add_class("dialog-panel")
        self.add(panel)
        heading = Gtk.Label(label=title)
        heading.set_xalign(0)
        heading.get_style_context().add_class("dialog-title")
        panel.pack_start(heading, False, False, 0)
        body = Gtk.Label(label=text)
        body.set_xalign(0)
        body.set_yalign(0)
        body.set_line_wrap(True)
        body.set_selectable(False)
        body.set_can_focus(False)
        body.set_margin_top(18)
        body.get_style_context().add_class("dialog-text")
        panel.pack_start(body, True, True, 0)
        self.connect("key-press-event", self.on_key_press)
        self.connect("delete-event", close_window)

    def on_key_press(self, _widget, event):
        if event.keyval == Gdk.KEY_Escape:
            return close_window(self)
        return False


def _command_text(args, *, required=False):
    try:
        result = subprocess.run(args, capture_output=True, text=True, check=True, timeout=3)
    except (OSError, subprocess.SubprocessError):
        if required:
            raise
        return ""
    return result.stdout.strip()


def collect_network_status():
    """Collect compact per-interface IPv4 details for the status dialog."""
    interfaces = {}

    def ensure(device):
        if device not in interfaces:
            interfaces[device] = {
                "addresses": [],
                "masks": [],
                "gateways": [],
                "dns": [],
            }
        return interfaces[device]

    # `ip -o` is available even when NetworkManager has not finished
    # populating its device details. Keep the interface/IP pair as the
    # primary information, just as the previous status view did.
    address_re = re.compile(r"^\d+:\s+(\S+)\s+inet\s+(\d+\.\d+\.\d+\.\d+)/(\d+)\b")
    for line in _command_text(["ip", "-o", "-4", "addr", "show", "scope", "global"], required=True).splitlines():
        match = address_re.match(line)
        if not match:
            continue
        device, address, prefix = match.groups()
        device = device.split("@", 1)[0]
        if device == "tailscale0":
            continue
        info = ensure(device)
        address_value = "%s/%s" % (address, prefix)
        if address_value not in info["addresses"]:
            info["addresses"].append(address_value)
        try:
            mask = str(ipaddress.ip_network("0.0.0.0/%s" % prefix).netmask)
        except ValueError:
            mask = "/%s" % prefix
        if mask not in info["masks"]:
            info["masks"].append(mask)

    # A default route can exist briefly before an address is reported, so
    # include its interface as well instead of silently losing that NIC.
    for line in _command_text(["ip", "-4", "route", "show", "default"]).splitlines():
        fields = line.split()
        if not fields or fields[0] != "default":
            continue
        gateway = fields[fields.index("via") + 1] if "via" in fields else ""
        device = fields[fields.index("dev") + 1] if "dev" in fields else ""
        device = device.split("@", 1)[0]
        if not device or device == "tailscale0":
            continue
        info = ensure(device)
        if gateway and gateway not in info["gateways"]:
            info["gateways"].append(gateway)

    # NetworkManager exposes the DNS servers attached to each connection.
    # Keep DNS per interface where possible; this matters on multi-NIC hosts.
    for device, info in list(interfaces.items()):
        profile = active_wifi_profile(device)
        if profile and profile.mode == "ap":
            del interfaces[device]
            continue
        if profile and _is_infrastructure_wifi_mode(profile.mode) and read_wifi_link(device).state == 'connected':
            info["role"] = "已连接 Wi‑Fi"
        for line in _command_text(["nmcli", "-g", "IP4.DNS", "device", "show", device]).splitlines():
            value = line.strip()
            if value and value not in info["dns"]:
                info["dns"].append(value)

    # If NetworkManager cannot report DNS (for example while a connection is
    # being reactivated), retain useful system resolver information once in
    # the dialog rather than repeating it on every interface card.
    system_dns = []
    try:
        with open("/etc/resolv.conf", encoding="utf-8") as resolv_file:
            for line in resolv_file:
                fields = line.split()
                if len(fields) >= 2 and fields[0] == "nameserver" and fields[1] not in system_dns:
                    system_dns.append(fields[1])
    except OSError:
        pass
    if not system_dns:
        for info in interfaces.values():
            system_dns.extend(value for value in info["dns"] if value not in system_dns)

    return interfaces, system_dns


class NetworkStatusWindow(SettingsPage):
    def __init__(self, parent):
        super().__init__()
        self._closed = False
        self._reading = False
        self._snapshot = None
        self.set_title("当前网络状态")
        self.set_resizable(False)
        self.set_decorated(False)
        self.set_type_hint(Gdk.WindowTypeHint.DIALOG)
        self.set_transient_for(parent)
        self.set_modal(False)
        self.get_style_context().add_class("dialog-window")
        make_rounded_window(self, radius=20, inset=0)

        panel = Gtk.Box(orientation=Gtk.Orientation.VERTICAL, spacing=0)
        panel.get_style_context().add_class("dialog-panel")
        self.add(panel)

        title = Gtk.Label(label="当前网络状态")
        title.set_xalign(0)
        title.get_style_context().add_class("dialog-title")
        panel.pack_start(title, False, False, 0)

        self.summary = Gtk.Label(label="正在读取网络状态…")
        self.summary.set_xalign(0)
        self.summary.set_margin_top(7)
        self.summary.get_style_context().add_class("dialog-text")
        panel.pack_start(self.summary, False, False, 0)
        self.content = Gtk.Box(orientation=Gtk.Orientation.VERTICAL, spacing=10)
        self.content.set_margin_top(16)
        panel.pack_start(self.content, False, False, 0)

        self.connect("key-press-event", self.on_key_press)
        self.connect("delete-event", close_window)
        self.connect("destroy", self.stop_status_polling)
        self._poll_source = GLib.timeout_add_seconds(2, self.poll_status)

    def on_page_shown(self):
        self.refresh_status()

    def poll_status(self):
        if self.get_visible():
            self.refresh_status()
        return True

    def stop_status_polling(self, *_args):
        self._closed = True
        GLib.source_remove(self._poll_source)

    def refresh_status(self):
        if self._closed or self._reading:
            return
        self._reading = True

        def worker():
            try:
                snapshot = collect_network_status()
            except (OSError, subprocess.SubprocessError):
                snapshot = None
            GLib.idle_add(self.render_status, snapshot)

        threading.Thread(target=worker, daemon=True).start()

    def render_status(self, snapshot):
        self._reading = False
        if self._closed or (snapshot is not None and snapshot == self._snapshot):
            return False
        self._snapshot = snapshot
        content = self.content
        for child in content.get_children():
            child.destroy()
        if snapshot is None:
            self.summary.set_text('暂无法读取当前网络状态')
            return False
        interfaces, system_dns = snapshot
        self.summary.set_text("检测到 %d 个活动网卡" % len(interfaces) if interfaces else "暂未检测到活动的 IPv4 网卡")
        if not interfaces:
            empty = Gtk.Label(label="请检查网线、Wi‑Fi 或 DHCP 配置。")
            empty.set_xalign(0)
            empty.set_line_wrap(True)
            empty.get_style_context().add_class("network-empty")
            content.pack_start(empty, False, False, 0)
        else:
            for device, info in interfaces.items():
                content.pack_start(self.interface_card(device, info), False, False, 0)
            if system_dns and not any(info["dns"] for info in interfaces.values()):
                content.pack_start(self.simple_row("系统 DNS", "、".join(system_dns)), False, False, 0)
                note = Gtk.Label(label="DNS 来源为系统解析器配置")
                note.set_xalign(0)
                note.get_style_context().add_class("network-note")
                content.pack_start(note, False, False, 0)

        content.show_all()
        return False

    @staticmethod
    def simple_row(key, value):
        row = Gtk.Grid(column_spacing=14)
        key_label = Gtk.Label(label=key)
        key_label.set_xalign(0)
        key_label.set_valign(Gtk.Align.START)
        key_label.set_width_chars(9)
        key_label.get_style_context().add_class("network-key")
        value_label = Gtk.Label(label=value)
        value_label.set_xalign(0)
        value_label.set_line_wrap(True)
        value_label.set_hexpand(True)
        value_label.set_max_width_chars(48)
        value_label.get_style_context().add_class("network-value")
        row.attach(key_label, 0, 0, 1, 1)
        row.attach(value_label, 1, 0, 1, 1)
        return row

    def interface_card(self, device, info):
        card = Gtk.Box(orientation=Gtk.Orientation.VERTICAL, spacing=8)
        card.get_style_context().add_class("network-card")
        heading = Gtk.Box(orientation=Gtk.Orientation.HORIZONTAL)
        name = Gtk.Label(label=device)
        name.set_xalign(0)
        name.get_style_context().add_class("network-name")
        heading.pack_start(name, True, True, 0)
        state = Gtk.Label(label=info.get("role", "活动"))
        state.set_xalign(1)
        state.get_style_context().add_class("network-meta")
        heading.pack_end(state, False, False, 0)
        card.pack_start(heading, False, False, 0)

        labels = (
            ("IPv4 地址", info["addresses"]),
            ("子网掩码", info["masks"]),
            ("默认网关", info["gateways"]),
            ("DNS", info["dns"]),
        )
        missing = []
        for key, values in labels:
            if not values:
                if key != "IPv4 地址":
                    missing.append(key)
                continue
            card.pack_start(self.simple_row(key, "、".join(values)), False, False, 0)
        if missing:
            note = Gtk.Label(label="未获取到：" + "、".join(missing))
            note.set_xalign(0)
            note.get_style_context().add_class("network-note")
            card.pack_start(note, False, False, 0)
        return card

    def on_key_press(self, _widget, event):
        if event.keyval == Gdk.KEY_Escape:
            return close_window(self)
        return False


class WebAccessWindow(SettingsPage):
    def __init__(self, parent=None):
        super().__init__()
        self.parent_window = parent
        self.set_title("Web 设置")
        self.set_default_size(620, 300)
        self.set_position(Gtk.WindowPosition.CENTER)
        self.set_resizable(False)
        self.set_decorated(False)
        self.set_type_hint(Gdk.WindowTypeHint.DIALOG)
        if parent is not None:
            self.set_transient_for(parent)
        self.connect("key-press-event", self.on_key_press)
        self.get_style_context().add_class("dialog-window")
        make_rounded_window(self, radius=20, inset=0)
        panel = Gtk.Box(orientation=Gtk.Orientation.VERTICAL, spacing=0)
        panel.get_style_context().add_class("dialog-panel")
        self.add(panel)
        title = Gtk.Label(label="Web 设置")
        title.set_xalign(0)
        title.get_style_context().add_class("dialog-title")
        panel.pack_start(title, False, False, 0)
        self.address = Gtk.Label()
        self.address.set_xalign(0)
        self.address.set_selectable(True)
        self.address.set_margin_top(16)
        self.address.get_style_context().add_class("dialog-text")
        panel.pack_start(self.address, False, False, 0)
        hint = Gtk.Label(label="在与大屏相同的私有局域网中打开上方地址即可使用，无需配对。")
        hint.set_xalign(0)
        hint.set_line_wrap(True)
        hint.set_margin_top(12)
        hint.get_style_context().add_class("dialog-text")
        panel.pack_start(hint, False, False, 0)
        self.status = Gtk.Label()
        self.status.set_xalign(0)
        self.status.set_margin_top(8)
        self.status.get_style_context().add_class("dialog-text")
        panel.pack_start(self.status, False, False, 0)
        footer = Gtk.Box(orientation=Gtk.Orientation.HORIZONTAL, spacing=10)
        footer.set_halign(Gtk.Align.END)
        refresh = Gtk.Button(label="刷新地址")
        refresh.get_style_context().add_class("secondary-button")
        refresh.connect("clicked", self.refresh_addresses)
        close = Gtk.Button(label="返回")
        close.get_style_context().add_class("primary-button")
        close.connect("clicked", lambda *_: self.destroy())
        footer.pack_start(refresh, False, False, 0)
        footer.pack_start(close, False, False, 0)
        pack_settings_actions(panel, footer, at_end=True)
        self.refresh_addresses()

    def on_key_press(self, _widget, event):
        if event.keyval == Gdk.KEY_Escape:
            return close_window(self)
        return False

    def refresh_addresses(self, *_args):
        try:
            found = re.findall(r"inet (\d+(?:\.\d+){3})/", subprocess.run(["ip", "-4", "-o", "addr", "show", "scope", "global"], capture_output=True, text=True, timeout=3, check=True).stdout)
            addresses = list(dict.fromkeys(found))
            self.address.set_text("访问地址：" + (" / ".join("http://%s/" % ip for ip in addresses) if addresses else "请先连接网络，再查看当前网络状态中的 IPv4 地址。"))
            self.status.set_text("在同一私有局域网内打开地址即可，无需配对。")
        except Exception as exc:
            self.address.set_text("暂时无法读取本机地址，请查看当前网络状态。")
            self.status.set_text(str(exc))


class Settings(Gtk.Window):
    def __init__(self):
        super().__init__()
        self.info_window = self.url_window = self.network_window = self.web_window = None
        self._closing = False
        self._shell_destroyed = False
        self._shell_status_timer = None
        self.pages = []
        self.set_title("设置中心")
        screen = Gdk.Screen.get_default()
        workarea = screen.get_monitor_workarea(screen.get_primary_monitor())
        self.set_default_size(min(840, workarea.width - 80), min(600, workarea.height - 80))
        self.set_position(Gtk.WindowPosition.CENTER)
        self.set_resizable(False)
        self.set_decorated(False)
        self.get_style_context().add_class("settings-window")
        make_rounded_window(self, radius=26, inset=14)
        panel = Gtk.Box(orientation=Gtk.Orientation.VERTICAL, spacing=12)
        panel.get_style_context().add_class("panel")
        panel.get_style_context().add_class("settings-shell")
        panel.set_margin_start(14); panel.set_margin_end(14)
        panel.set_margin_top(14); panel.set_margin_bottom(14)
        self.add(panel)
        header = Gtk.Box(spacing=10)
        self.back_button = Gtk.Button(label="返回上一级")
        self.back_button.set_no_show_all(True)
        self.back_button.get_style_context().add_class('back-link')
        self.back_button.connect('clicked', self.go_back)
        header.pack_start(self.back_button, False, False, 0)
        brand_badge = Gtk.Box()
        brand_badge.set_halign(Gtk.Align.CENTER)
        brand_badge.set_valign(Gtk.Align.CENTER)
        brand_badge.get_style_context().add_class('brand-mark')
        brand_badge.pack_start(make_icon_widget('brand', '#ffffff', '■', size=17), True, True, 0)
        header.pack_start(brand_badge, False, False, 0)
        title = Gtk.Label(label="设置中心"); title.set_xalign(0); title.get_style_context().add_class('dialog-title')
        header.pack_start(title, False, False, 0)
        self.header_ip_label = Gtk.Label()
        self.header_ip_label.set_no_show_all(True)
        self.header_ip_label.get_style_context().add_class('header-ip-pill')
        self.header_ip_label.set_valign(Gtk.Align.CENTER)
        header.pack_start(self.header_ip_label, False, False, 0)
        header_spacer = Gtk.Box()
        header.pack_start(header_spacer, True, True, 0)
        close = Gtk.Button(label="关闭"); close.connect('clicked', lambda *_: self.destroy())
        close.get_style_context().add_class('wifi-action')
        self.close_button = close
        header.pack_end(close, False, False, 0)
        panel.pack_start(header, False, False, 0)
        body = Gtk.Box(spacing=16); panel.pack_start(body, True, True, 0)
        sidebar = Gtk.Box(orientation=Gtk.Orientation.VERTICAL, spacing=10)
        sidebar.set_size_request(116, -1)
        self.nav_buttons = {}
        for label, action in [('大屏设置', 'url'), ('网络设置', 'network'), ('设备维护', 'maintenance')]:
            button = Gtk.Button(label=label, focus_on_click=False)
            button.get_style_context().add_class('settings-nav')
            button.connect('clicked', self.activate, action)
            sidebar.pack_start(button, False, False, 0)
            self.nav_buttons[action] = button
        self.sidebar_gateway_version = Gtk.Label()
        self.sidebar_gateway_version.set_xalign(0)
        self.sidebar_gateway_version.set_no_show_all(True)
        local_version = read_local_system_version()
        self.sidebar_gateway_version.get_style_context().add_class(
            'sidebar-version-sub' if local_version else 'sidebar-version'
        )
        sidebar.pack_end(self.sidebar_gateway_version, False, False, 0)
        if local_version:
            version_label = Gtk.Label(label='系统 ' + local_version)
            version_label.set_xalign(0)
            version_label.get_style_context().add_class('sidebar-version')
            sidebar.pack_end(version_label, False, False, 0)
        body.pack_start(sidebar, False, False, 0)
        body.pack_start(Gtk.Separator(orientation=Gtk.Orientation.VERTICAL), False, False, 0)
        self.stack = Gtk.Stack()
        self.stack.set_transition_type(Gtk.StackTransitionType.NONE)
        self.stack.set_hexpand(True); self.stack.set_vexpand(True)
        content_column = Gtk.Box(orientation=Gtk.Orientation.VERTICAL, spacing=8)
        content_column.set_hexpand(True)
        content_column.pack_start(self.stack, True, True, 0)
        body.pack_start(content_column, True, True, 0)
        self.connect('key-press-event', self.on_key_press)
        self.connect('destroy', self.destroy_children)
        self.activate(None, 'url')
        self._shell_status_timer = GLib.timeout_add(120, self._schedule_shell_status)

    def _schedule_shell_status(self):
        self._shell_status_timer = None
        if self._shell_destroyed:
            return False

        def worker():
            primary_ip = ''
            gw_version = ''
            try:
                interfaces, _ = collect_network_status()
                for info in interfaces.values():
                    addrs = info.get('addresses') or []
                    if addrs:
                        primary_ip = addrs[0].split('/', 1)[0]
                        break
            except Exception:
                pass
            try:
                binary = '/usr/local/bin/canteen-agent'
                if os.path.exists(binary):
                    value = _command_text([binary, '--version'])
                    if value:
                        stripped = value.strip().lstrip('v')
                        if stripped:
                            gw_version = '网关 v' + stripped
            except Exception:
                pass
            if not self._shell_destroyed:
                GLib.idle_add(self._apply_shell_status, primary_ip, gw_version)

        threading.Thread(target=worker, daemon=True).start()
        return False

    def _apply_shell_status(self, primary_ip, gw_version):
        if self._shell_destroyed:
            return False
        if primary_ip:
            self.header_ip_label.set_text(primary_ip)
            self.header_ip_label.show()
        if gw_version:
            self.sidebar_gateway_version.set_text(gw_version)
            self.sidebar_gateway_version.show()
        return False

    def show_page(self, page):
        if self._closing or page._page_destroyed:
            return
        if page.get_parent() is None:
            route = page
            if page.scroll_page:
                # List pages already own their viewport and keep controls outside it.
                route = Gtk.ScrolledWindow()
                route.get_style_context().add_class("settings-route")
                route.set_policy(Gtk.PolicyType.NEVER, Gtk.PolicyType.EXTERNAL)
                route.add(page)
            self.stack.add_named(route, str(id(page)))
            page.route_container = route
            self.pages.append(page)
            Gtk.Widget.show_all(route)
        self.stack.set_visible_child(page.route_container)
        self.stack.queue_draw()
        self.set_default(getattr(page, "default_widget", None))
        self.back_button.set_sensitive(isinstance(page.route_parent, SettingsPage))
        self.back_button.set_visible(isinstance(page.route_parent, SettingsPage))
        if getattr(page, 'focus_navigation_on_show', False):
            self.set_focus(self.back_button if self.back_button.get_visible() else self.close_button)
        # Nested pages share the header navigation, instead of repeating it
        # at the bottom of each form.
        if isinstance(page.route_parent, SettingsPage):
            def hide_duplicate_return(widget):
                if isinstance(widget, Gtk.Button) and widget.get_label() == '返回':
                    widget.set_no_show_all(True)
                    widget.hide()
                elif isinstance(widget, Gtk.Container):
                    for child in widget.get_children():
                        hide_duplicate_return(child)
            hide_duplicate_return(page)
        shown = getattr(page, 'on_page_shown', None)
        if shown is not None:
            shown()

    def page_closed(self, page):
        if page in self.pages:
            self.pages.remove(page)
        container = getattr(page, 'route_container', None)
        if container is not None and container.get_parent() is self.stack:
            self.stack.remove(container)
        parent = page.route_parent
        if not self._closing and isinstance(parent, SettingsPage) and not parent._page_destroyed:
            parent.set_sensitive(True)
            self.show_page(parent)
        elif not self._closing and parent is self:
            self.destroy()

    def go_back(self, *_args):
        page = self.active_page()
        if page is not None and isinstance(page.route_parent, SettingsPage):
            if isinstance(page, WifiChooser) and page.dismiss_password_editor():
                return
            if isinstance(page, SavedWifiWindow):
                page.go_back()
            else:
                page.destroy()

    def active_page(self):
        container = self.stack.get_visible_child()
        return next((page for page in self.pages if getattr(page, 'route_container', None) is container), None)

    def active_window(self):
        return self

    def destroy_children(self, *_args):
        self._closing = True
        self._shell_destroyed = True
        if self._shell_status_timer is not None:
            try:
                GLib.source_remove(self._shell_status_timer)
            except Exception:
                pass
            self._shell_status_timer = None
        for page in list(reversed(self.pages)):
            page.destroy()
        self.pages.clear()

    def show_child(self, name, factory):
        page = getattr(self, name, None)
        if page is None or page._page_destroyed:
            page = factory(); setattr(self, name, page)
        page.show_all()
        return page

    def on_key_press(self, _widget, event):
        if event.keyval == Gdk.KEY_Escape:
            if self.back_button.get_sensitive(): self.go_back()
            else: self.destroy()
            return True
        return False

    def activate(self, _button, action):
        current = self.active_page()
        if current is not None and ((action == "url" and current is self.url_window) or (action == "network" and current is self.network_window)):
            return
        wifi = current.chooser if isinstance(current, SavedWifiWindow) else current
        if isinstance(current, NetworkConfirmationWindow) or (
            isinstance(wifi, WifiChooser) and (wifi.pending_confirmation or
                                               wifi.password_editor and wifi.password_editor.confirmation)
        ):
            return
        # Leaving a category disposes its routes and async callbacks together.
        self._closing = True
        for page in list(reversed(self.pages)):
            page.destroy()
        self.pages.clear()
        self._closing = False
        self.info_window = self.url_window = self.network_window = self.web_window = None
        for key, button in self.nav_buttons.items():
            context = button.get_style_context()
            context.remove_class('nav-active')
            if key == action:
                context.add_class('nav-active')
        if action == 'url':
            self.show_child('url_window', lambda: UrlEditor(self))
        elif action == 'network':
            self.show_child('network_window', lambda: NetworkMenu(self))
        elif action == 'maintenance':
            self.show_child('info_window', lambda: MaintenancePage(self))
        elif action in ('status', 'version'):
            self.show_info(action)
        elif action == 'webcontrol':
            self.show_child('web_window', lambda: WebAccessWindow(self))

    def show_info(self, action):
        if action == 'status':
            return self.show_child('info_window', lambda: NetworkStatusWindow(self))
        return self.show_child('info_window', lambda: SystemInformationPage(self))


class MaintenancePage(SettingsPage):
    def __init__(self, parent):
        super().__init__()
        self.set_transient_for(parent)
        self._status_timer = None
        self._status_pills = {}
        panel = Gtk.Box(orientation=Gtk.Orientation.VERTICAL, spacing=18)
        panel.get_style_context().add_class('dialog-panel'); self.add(panel)
        title = Gtk.Label(label='设备维护'); title.set_xalign(0)
        title.get_style_context().add_class('dialog-title'); panel.pack_start(title, False, False, 0)
        hint = Gtk.Label(label='管理平台连接、应用更新与设备信息'); hint.set_xalign(0)
        hint.get_style_context().add_class('hint'); panel.pack_start(hint, False, False, 0)
        grid = Gtk.Grid(column_spacing=12, row_spacing=12)
        grid.set_column_homogeneous(True)
        panel.pack_start(grid, False, False, 0)
        options = [
            ('update', '↑', '系统更新', '检查并安装应用新版本', lambda: SystemUpdatePage(self), 'green'),
            ('platform', '⇄', '运维平台', '设置服务端并查看连接状态', lambda: ServerConfigWindow(self), 'violet'),
            ('browser', '↻', '浏览器维护', '清理缓存并重新加载大屏', lambda: BrowserMaintenancePage(self), 'amber'),
            ('info', 'i', '系统信息', '查看版本、时区和 NTP 校时', lambda: SystemInformationPage(self), ''),
        ]
        for index, (icon_name, glyph_text, label, description, callback, color) in enumerate(options):
            button = Gtk.Button(); button.set_hexpand(True)
            button.get_style_context().add_class('option-card')
            row = Gtk.Box(spacing=10); row.get_style_context().add_class('option-content')
            badge = Gtk.Box(); badge.set_valign(Gtk.Align.CENTER)
            badge.get_style_context().add_class('icon-badge')
            if color: badge.get_style_context().add_class(color)
            icon = make_icon_widget(icon_name, ICON_COLOR_HEX.get(color, '#0066cc'), glyph_text, size=20, color_class=color)
            badge.pack_start(icon, True, True, 0); row.pack_start(badge, False, False, 0)
            text = Gtk.Box(orientation=Gtk.Orientation.VERTICAL, spacing=4)
            title = Gtk.Label(label=label); title.set_xalign(0); title.get_style_context().add_class('option-title')
            detail = Gtk.Label(label=description); detail.set_xalign(0); detail.set_line_wrap(True); detail.set_max_width_chars(14)
            detail.get_style_context().add_class('option-text')
            pill = Gtk.Label()
            pill.set_xalign(0)
            pill.set_halign(Gtk.Align.START)
            pill.set_no_show_all(True)
            pill.get_style_context().add_class('card-status-pill')
            text.pack_start(title, False, False, 0); text.pack_start(detail, False, False, 0)
            text.pack_start(pill, False, False, 0)
            self._status_pills[icon_name] = pill
            row.pack_start(text, True, True, 0); button.add(row)
            button.connect('clicked', lambda _button, factory=callback: factory().show_all())
            grid.attach(button, index % 2, index // 2, 1, 1)
        self.connect('destroy', self._cancel_status_timer)
        self._status_timer = GLib.timeout_add(140, self._schedule_card_status)

    def _cancel_status_timer(self, *_args):
        if self._status_timer is not None:
            try:
                GLib.source_remove(self._status_timer)
            except Exception:
                pass
            self._status_timer = None

    def _set_pill(self, key, label, tone):
        pill = self._status_pills.get(key)
        if pill is None or self._page_destroyed:
            return
        ctx = pill.get_style_context()
        for cls in ('ok', 'warn', 'neutral'):
            ctx.remove_class(cls)
        ctx.add_class(tone)
        pill.set_text(label)
        pill.show()

    def _schedule_card_status(self):
        self._status_timer = None
        if self._page_destroyed:
            return False

        def worker():
            results = []
            try:
                upd = terminal_network_request('updates', timeout=3)
                if isinstance(upd, dict):
                    if upd.get('available'):
                        results.append(('update', '发现新版本', 'ok'))
                    elif upd.get('status') == 'up-to-date':
                        results.append(('update', '已是最新', 'neutral'))
            except Exception:
                pass
            try:
                ag = terminal_network_request('agent', timeout=3)
                if isinstance(ag, dict):
                    if not str(ag.get('url') or '').strip():
                        results.append(('platform', '未配置', 'neutral'))
                    elif ag.get('connectionStatus') == 'connected':
                        results.append(('platform', '已连接', 'ok'))
                    elif ag.get('connectionStatus') == 'disconnected':
                        results.append(('platform', '未连接', 'warn'))
                    else:
                        results.append(('platform', '状态未知', 'neutral'))
            except Exception:
                pass
            try:
                clk = terminal_network_request('time', timeout=3)
                if isinstance(clk, dict) and 'ntpSynchronized' in clk:
                    if clk.get('ntpSynchronized'):
                        results.append(('info', 'NTP 已同步', 'ok'))
                    else:
                        results.append(('info', '未同步', 'neutral'))
            except Exception:
                pass
            if results and not self._page_destroyed:
                GLib.idle_add(self._apply_card_status, results)

        threading.Thread(target=worker, daemon=True).start()
        return False

    def _apply_card_status(self, results):
        if self._page_destroyed:
            return False
        for key, label, tone in results:
            self._set_pill(key, label, tone)
        return False


class SystemInformationPage(SettingsPage):
    focus_navigation_on_show = True

    def __init__(self, parent):
        super().__init__()
        self.set_transient_for(parent)
        self.set_title('系统信息')
        self.reading = False
        self.action = None
        self.poll_source = None
        self.saved_input = ''
        self.generation = 0
        panel = Gtk.Box(orientation=Gtk.Orientation.VERTICAL, spacing=7)
        panel.get_style_context().add_class('dialog-panel')
        self.add(panel)

        def add_label(text, style='dialog-text'):
            label = Gtk.Label(label=text)
            label.set_xalign(0)
            label.set_line_wrap(True)
            label.set_line_wrap_mode(Pango.WrapMode.WORD_CHAR)
            label.set_max_width_chars(46)
            label.get_style_context().add_class(style)
            panel.pack_start(label, False, False, 0)
            return label

        add_label('系统信息', 'dialog-title')
        try:
            with open('/var/lib/screen-kiosk/version', encoding='utf-8') as source:
                version = source.readline().strip() or '版本信息不可用'
        except OSError:
            version = '版本信息不可用'
        add_label('系统版本：' + ('v' + version.lstrip('v') if version != '版本信息不可用' else '暂不可用'))
        gateway_version = add_label('网关版本：读取中…')

        def read_gateway_version():
            binary = '/usr/local/bin/canteen-agent'
            value = _command_text([binary, '--version'])
            label = 'v' + value.lstrip('v') if value else ('暂不可用' if os.path.exists(binary) else '未安装')
            GLib.idle_add(gateway_version.set_text, '网关版本：' + label)

        threading.Thread(target=read_gateway_version, daemon=True).start()
        panel.pack_start(Gtk.Separator(), False, False, 2)
        self.clock = add_label('设备时间：读取中…')
        self.timezone = add_label('时区：读取中…')
        self.sync = add_label('NTP：读取中…')
        self.configured = add_label('配置的 NTP 服务器：读取中…')
        self.current = add_label('当前校时目标：读取中…')
        label = add_label('NTP 服务器', 'form-label')
        self.server = Gtk.Entry()
        self.server.get_style_context().add_class('form-entry')
        self.server.set_max_length(254)
        self.server.set_width_chars(16)
        self.server.set_placeholder_text('输入 IP 地址或主机名')
        label.set_mnemonic_widget(self.server)
        self.server.connect('activate', self.save)
        panel.pack_start(self.server, False, False, 0)
        footer = Gtk.Box(spacing=10)
        footer.set_halign(Gtk.Align.END)
        self.save_button = Gtk.Button(label='保存服务器')
        self.save_button.get_style_context().add_class('primary-button')
        self.save_button.connect('clicked', self.save)
        self.retry_button = Gtk.Button(label='立即尝试 NTP 同步')
        self.retry_button.get_style_context().add_class('secondary-button')
        self.retry_button.connect('clicked', lambda _button: self.request('ntp'))
        footer.pack_start(self.retry_button, False, False, 0)
        footer.pack_start(self.save_button, False, False, 0)
        pack_settings_actions(panel, footer)
        self.message = add_label('', 'hint')
        self.message.set_no_show_all(True)
        self.connect('destroy', self.stop_poll)

    def show_message(self, message):
        self.message.set_text(message)
        self.message.set_visible(bool(message))

    def on_page_shown(self):
        self.request()
        if self.poll_source is None:
            self.poll_source = GLib.timeout_add_seconds(3, self.poll)

    def stop_poll(self, *_args):
        if self.poll_source is not None:
            GLib.source_remove(self.poll_source)
            self.poll_source = None

    def poll(self):
        if self._page_destroyed or not self.get_visible():
            self.poll_source = None
            return False
        self.request()
        return True

    def save(self, *_args):
        server = self.server.get_text().strip()
        if not server:
            self.show_message('请输入一个 NTP 服务器的 IP 地址或主机名。')
            return
        self.request('ntp-server', server)

    def request(self, action=None, server=None):
        if self._page_destroyed or self.action or (self.reading and action is None):
            return
        if action:
            self.action = action
            self.generation += 1
            for widget in (self.server, self.save_button, self.retry_button):
                widget.set_sensitive(False)
            self.show_message('正在保存…' if server else '等待 NTP 响应…')
        else:
            self.reading = True
        body = None if not action else {'source': action}
        if server:
            body['ntpServer'] = server
        generation = self.generation

        def worker():
            try:
                value = terminal_network_request('time', body, timeout=23 if action else 6)
                if not isinstance(value, dict):
                    raise ValueError('终端服务返回了无效校时状态')
            except (OSError, RuntimeError, ValueError) as error:
                GLib.idle_add(self.finished, action, generation, None, str(error))
            else:
                GLib.idle_add(self.finished, action, generation, value, '')

        threading.Thread(target=worker, daemon=True).start()

    def finished(self, action, generation, value, error):
        if self._page_destroyed:
            return False
        if action:
            self.action = None
            for widget in (self.server, self.save_button, self.retry_button):
                widget.set_sensitive(True)
            self.show_message(error or ('NTP 服务器已保存。' if action == 'ntp-server' else '设备时间已通过 NTP 校准。'))
        else:
            self.reading = False
            if self.action or self.generation != generation:
                return False
        if value is None:
            if action is None:
                self.sync.set_text('NTP：暂无法读取')
                self.current.set_text('当前校时目标：暂无法读取')
            return False
        epoch = value.get('unixMillis')
        date = time.strftime('%Y-%m-%d %H:%M:%S', time.localtime(epoch / 1000)) if isinstance(epoch, (int, float)) else '未提供'
        self.clock.set_text('设备时间：' + date)
        self.timezone.set_text('时区：' + (value.get('timezone') or '未提供'))
        synchronized = value.get('ntpSynchronized')
        enabled = value.get('ntpEnabled')
        self.sync.set_text('NTP：' + ('已启用' if enabled else '未启用')
                           + '　系统时钟：' + ('已同步' if synchronized else '尚未同步'))
        configured = (value.get('ntpServer') or '').strip()
        self.configured.set_text('配置的 NTP 服务器：' + (configured or '未提供'))
        sources = dict.fromkeys(filter(None, (value.get('ntpServerName'), value.get('ntpServerAddress'))))
        self.current.set_text('当前校时目标：' + (' · '.join(sources) if sources else '尚未选择'))
        if action == 'ntp-server' or self.server.get_text() == self.saved_input:
            self.saved_input = configured if len(configured.split()) == 1 else ''
            if self.server.get_text() != self.saved_input:
                self.server.set_text(self.saved_input)
                self.server.set_position(-1)
        return False


class SystemUpdatePage(SettingsPage):
    """Manual system-app update controls backed by the terminal update API."""
    BUSY = {'queued', 'running', 'checking', 'downloading', 'installing', 'verifying', 'recovering', 'applying', 'health_check', 'rolling_back'}

    def __init__(self, parent):
        super().__init__()
        self.set_transient_for(parent)
        self._closed = False
        self._request_busy = False
        self._active_action = None
        self._poll_source = None
        self.value = {}
        self.set_title('系统更新')
        panel = Gtk.Box(orientation=Gtk.Orientation.VERTICAL, spacing=14)
        panel.get_style_context().add_class('dialog-panel')
        self.add(panel)
        title = Gtk.Label(label='系统更新'); title.set_xalign(0)
        title.get_style_context().add_class('dialog-title'); panel.pack_start(title, False, False, 0)
        intro = Gtk.Label(label='更新系统应用内容，保留本机现有配置。安装期间大屏会短暂中断。更新不会自动安装。')
        intro.set_xalign(0); intro.set_line_wrap(True); intro.get_style_context().add_class('dialog-text')
        panel.pack_start(intro, False, False, 0)
        self.current = Gtk.Label(label='当前版本：读取中…'); self.current.set_xalign(0)
        panel.pack_start(self.current, False, False, 0)
        self.available = Gtk.Label(label='可用版本：—'); self.available.set_xalign(0)
        panel.pack_start(self.available, False, False, 0)
        self.notes = Gtk.Label(); self.notes.set_xalign(0); self.notes.set_line_wrap(True)
        self.notes.get_style_context().add_class('hint'); panel.pack_start(self.notes, False, False, 0)
        self.progress = Gtk.ProgressBar(); self.progress.set_show_text(True)
        self.progress.set_no_show_all(True)
        panel.pack_start(self.progress, False, False, 0)
        self.status = Gtk.Label(label='正在连接更新服务…'); self.status.set_xalign(0); self.status.set_line_wrap(True)
        self.status.get_style_context().add_class('wifi-status'); panel.pack_start(self.status, False, False, 0)
        actions = Gtk.Box(spacing=8)
        self.buttons = {}
        for action, label in [('check', '检查更新'), ('download', '下载更新'), ('install', '安装更新'), ('cancel', '取消下载')]:
            button = Gtk.Button(label=label); button.get_style_context().add_class('wifi-action')
            if action == 'install': button.get_style_context().add_class('update-install')
            if action == 'cancel': button.set_no_show_all(True)
            button.connect('clicked', lambda _button, task=action: self.request(task))
            self.buttons[action] = button; actions.pack_start(button, False, False, 0)
        pack_settings_actions(panel, actions)
        self.connect('destroy', self._on_destroy)
        GLib.idle_add(self.request)

    def _on_destroy(self, *_args):
        self._closed = True
        if self._poll_source is not None:
            GLib.source_remove(self._poll_source)
            self._poll_source = None

    def on_page_shown(self):
        if self._poll_source is None and not self._closed:
            self._poll_source = GLib.timeout_add_seconds(5, self._poll)

    def _poll(self):
        self._poll_source = None
        if self._closed:
            return False
        if self.get_visible():
            self.request()
        if not self._closed and self.get_visible():
            self._poll_source = GLib.timeout_add_seconds(5, self._poll)
        return False

    def request(self, action=None):
        if self._closed or (self._request_busy and not (action == 'cancel' and (self.value.get('status') == 'downloading' or self._active_action == 'download'))):
            return False
        if action == 'install':
            self.confirm_install()
            return False
        if action == 'download' and not (self.value.get('available') and self.value.get('availableVersion')):
            return False
        is_cancel = action == 'cancel'
        if not is_cancel:
            self._request_busy = True
            self._active_action = action
        self._render_buttons()
        body = None if action is None else ({} if action in ('check', 'cancel') else {'version': self.value['availableVersion']})
        endpoint = 'updates' if action is None else 'updates/' + action
        def worker():
            try:
                value = terminal_network_request(endpoint, body)
                error = value.get('error', '') if isinstance(value, dict) else '更新服务返回了无效数据'
            except Exception as exc:
                value, error = self.value, str(exc) or '无法连接更新服务'
            GLib.idle_add(self.finished, action, value, error)
        threading.Thread(target=worker, daemon=True).start()
        return False

    def install_request(self):
        version = self.value.get('availableVersion')
        source = self.value.get('source') or ''
        digest = self.value.get('packageSha256') or ''
        if not (self.value.get('available') and version and self.value.get('downloaded')):
            return None
        if source == 'local' and not re.fullmatch(r'[0-9a-fA-F]{64}', digest):
            return None
        return {'version': version, 'source': source, 'packageSha256': digest}

    def confirm_install(self):
        request = self.install_request()
        if not self._request_busy and request:
            SystemUpdateConfirmPage(self, request).show_all()

    def install_confirmed(self, expected):
        if self._request_busy:
            return False
        if self.install_request() != expected:
            self.status.set_text('可用版本或升级包已变化，请重新确认安装。')
            return False
        self._request_busy = True
        self._render_buttons()
        def worker():
            try:
                value = terminal_network_request('updates/install', expected)
                error = value.get('error', '') if isinstance(value, dict) else '更新服务返回了无效数据'
            except Exception as exc:
                value, error = self.value, str(exc) or '无法连接更新服务'
            GLib.idle_add(self.finished, 'install', value, error)
        threading.Thread(target=worker, daemon=True).start()
        return False

    def finished(self, action, value, error):
        if self._closed:
            return False
        if action != 'cancel':
            self._request_busy = False
            self._active_action = None
        if isinstance(value, dict):
            self.value = value
        if error:
            self.value = {}
            self.current.set_text('当前版本：暂无法读取')
            self.available.set_text('可用版本：暂无法确认')
            self.notes.set_text('')
            self.status.set_text('更新服务暂不可用：' + error)
        else:
            self.current.set_text('当前版本：' + str(self.value.get('currentVersion') or '未知'))
            available = self.value.get('availableVersion') if self.value.get('available') else ('尚未确认' if self.value.get('status') == 'failed' else '尚未检查' if self.value.get('status') == 'idle' else '暂无新版本')
            self.available.set_text('可用版本：' + str(available or '—'))
            notes = self.value.get('notes') or ''
            size = self.value.get('totalBytes')
            if size:
                notes = (notes + '  ' if notes else '') + '更新包大小：%.1f MB' % (size / 1048576)
            self.notes.set_text(str(notes))
            total = self.value.get('totalBytes') or 0
            done = self.value.get('downloadedBytes') or 0
            progress = self.value.get('progress')
            if progress is None:
                progress = (100 * done / total) if total else 0
            fraction = float(progress) / 100
            self.progress.set_fraction(max(0.0, min(1.0, fraction)))
            self.progress.set_text('%d%%' % round(max(0.0, min(100.0, fraction * 100))))
            phase = self.value.get('phase') or self.value.get('status') or 'idle'
            messages = {'idle': '尚未检查更新', 'checking': '正在检查更新…', 'available': '发现新版本，可下载', 'downloading': '正在下载更新…', 'downloaded': '更新包已下载，可安装', 'installing': '正在安装更新，大屏将短暂中断…', 'succeeded': '系统更新完成', 'failed': '更新失败', 'rolled_back': '更新未完成，系统已回滚'}
            needs_recheck = available and self.value.get('downloaded') and self.value.get('source') == 'local' and not self.install_request()
            self.status.set_text('请重新上传本地升级包后确认安装。' if needs_recheck else
                                 self.value.get('message') or messages.get(phase, str(phase)))
        self._render_buttons()
        return False

    def _render_buttons(self):
        status = self.value.get('status', '')
        phase = self.value.get('phase', '')
        busy = self._request_busy or status in self.BUSY or phase in self.BUSY
        self.progress.set_visible(busy)
        available = bool(self.value.get('available') and self.value.get('availableVersion'))
        downloaded = bool(self.value.get('downloaded'))
        self.buttons['check'].set_sensitive(not busy)
        self.buttons['download'].set_sensitive(not busy and available and not downloaded)
        self.buttons['install'].set_sensitive(not busy and bool(self.install_request()))
        self.buttons['cancel'].set_sensitive(status == 'downloading' or phase == 'downloading' or (self._request_busy and self._active_action == 'download'))
        self.buttons['cancel'].set_visible(self.buttons['cancel'].get_sensitive())


class SystemUpdateConfirmPage(SettingsPage):
    def __init__(self, parent, request):
        super().__init__()
        self.request = request
        self.set_transient_for(parent)
        panel = Gtk.Box(orientation=Gtk.Orientation.VERTICAL, spacing=14)
        panel.get_style_context().add_class('dialog-panel'); self.add(panel)
        title = Gtk.Label(label='确认安装更新'); title.set_xalign(0)
        title.get_style_context().add_class('dialog-title'); panel.pack_start(title, False, False, 0)
        source = '本地上传的' if request['source'] == 'local' else ''
        message = Gtk.Label(label='将安装%s版本 %s。安装会短暂中断大屏，并保留现有配置。现在继续吗？' % (source, request['version']))
        message.set_xalign(0); message.set_line_wrap(True); message.get_style_context().add_class('dialog-text')
        panel.pack_start(message, False, False, 0)
        actions = Gtk.Box(spacing=8); actions.set_halign(Gtk.Align.END)
        cancel = Gtk.Button(label='返回'); cancel.get_style_context().add_class('secondary-button')
        cancel.connect('clicked', lambda *_: self.destroy()); actions.pack_start(cancel, False, False, 0)
        install = Gtk.Button(label='确认安装'); install.get_style_context().add_class('primary-button')
        install.connect('clicked', self._install); actions.pack_start(install, False, False, 0)
        pack_settings_actions(panel, actions, at_end=True)

    def _install(self, *_args):
        parent = self.route_parent
        self.destroy()
        if isinstance(parent, SystemUpdatePage) and not parent._page_destroyed:
            parent.install_confirmed(self.request)


class UrlEditor(SettingsPage):
    def __init__(self, parent=None):
        super().__init__()
        self.parent_window = parent
        self.set_title("大屏设置")
        self.set_default_size(650, 450)
        self.set_position(Gtk.WindowPosition.CENTER)
        self.set_resizable(False)
        self.set_decorated(False)
        self.set_type_hint(Gdk.WindowTypeHint.DIALOG)
        if parent is not None:
            self.set_transient_for(parent)
            self.set_modal(False)
        self.get_style_context().add_class("dialog-window")
        make_rounded_window(self, radius=20, inset=0)

        try:
            with open("/var/lib/screen-kiosk/kiosk-url", encoding="utf-8") as url_file:
                current = url_file.read().strip()
        except OSError:
            current = ""

        panel = Gtk.Box(orientation=Gtk.Orientation.VERTICAL, spacing=0)
        panel.get_style_context().add_class("dialog-panel")
        self.add(panel)
        title = Gtk.Label(label="大屏设置")
        title.set_xalign(0)
        title.get_style_context().add_class("dialog-title")
        panel.pack_start(title, False, False, 0)
        description = Gtk.Label(label="设置启动后打开的网址；留空保存将显示本地配置提示页")
        description.set_xalign(0)
        description.set_margin_top(7)
        description.get_style_context().add_class("dialog-text")
        panel.pack_start(description, False, False, 0)
        label = Gtk.Label(label="完整网址")
        label.set_xalign(0)
        label.set_margin_top(22)
        label.get_style_context().add_class("form-label")
        panel.pack_start(label, False, False, 0)
        self.entry = Gtk.Entry()
        self.entry.set_text(current)
        self.entry.set_placeholder_text("请输入 http:// 或 https:// 开头的大屏网址")
        self.entry.set_activates_default(True)
        self.entry.get_style_context().add_class("form-entry")
        self.entry.set_margin_top(8)
        panel.pack_start(self.entry, False, False, 0)
        self.error = Gtk.Label()
        self.error.set_xalign(0)
        self.error.set_margin_top(7)
        self.error.get_style_context().add_class("error-text")
        hide_empty_settings_label(self.error)
        panel.pack_start(self.error, False, False, 0)

        footer = Gtk.Box(orientation=Gtk.Orientation.HORIZONTAL, spacing=10)
        footer.set_halign(Gtk.Align.END)
        cancel = Gtk.Button(label="取消")
        cancel.get_style_context().add_class("secondary-button")
        cancel.connect("clicked", lambda *_: self.destroy())
        save = Gtk.Button(label="保存")
        save.get_style_context().add_class("primary-button")
        save.connect("clicked", self.save)
        footer.pack_start(cancel, False, False, 0)
        footer.pack_start(save, False, False, 0)
        pack_settings_actions(panel, footer, at_end=True)
        self.set_default(save)
        self.connect("key-press-event", self.on_key_press)
        self.connect("delete-event", close_window)
        # Do not open with the whole URL painted as a blue selection; the
        # clean form should look like a value ready to review. The user can
        # still click or press Ctrl+A when replacing it.
        GLib.idle_add(self.clear_entry_selection)

    def clear_entry_selection(self):
        self.entry.select_region(0, 0)
        self.entry.set_position(-1)
        return False

    def on_key_press(self, _widget, event):
        if event.keyval == Gdk.KEY_Escape:
            return close_window(self)
        return False

    def show_cache_result(self, request_id):
        result_path = "/var/lib/screen-kiosk/cache-clear.result"
        try:
            with open(result_path, encoding="utf-8") as result_file:
                result = json.load(result_file)
            if result.get("id") != request_id:
                return
            if result.get("ok"):
                self.cache_status.set_text("网页缓存已清理，正在重新打开大屏。")
            else:
                self.cache_status.set_text("清理未完成：" + str(result.get("error", "未知错误")) + "。浏览器将恢复运行。")
            os.unlink(result_path)
        except (OSError, ValueError):
            self.cache_status.set_text("清理请求已提交，但暂未收到完成结果；请稍后检查大屏。")

    def clear_cache(self, _button):
        for pending_path in (
            "/var/lib/screen-kiosk/cache-clear.processing",
            "/var/lib/screen-kiosk/cache-clear.request",
        ):
            try:
                with open(pending_path, encoding="utf-8") as pending_file:
                    pending = json.load(pending_file)
                pending_id = pending.get("id", "")
            except FileNotFoundError:
                continue
            except (OSError, ValueError):
                self.cache_status.set_text("发现无法识别的清理请求，请联系维护人员。")
                return
            if not isinstance(pending_id, str) or not re.fullmatch(
                r"[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}", pending_id
            ):
                self.cache_status.set_text("发现无法识别的清理请求，请联系维护人员。")
                return
            self._restart_for_cache_request(pending_id)
            return

        request_id = str(uuid.uuid4())
        request_path = "/var/lib/screen-kiosk/cache-clear.request"
        temporary_path = request_path + "." + request_id + ".tmp"
        payload = json.dumps({"id": request_id}, ensure_ascii=True).encode("ascii") + b"\n"
        try:
            descriptor = os.open(temporary_path, os.O_WRONLY | os.O_CREAT | os.O_EXCL, 0o600)
            with os.fdopen(descriptor, "wb") as request_file:
                request_file.write(payload)
                request_file.flush()
                os.fsync(request_file.fileno())
            os.link(temporary_path, request_path)
            os.unlink(temporary_path)
        except FileExistsError:
            try:
                os.unlink(temporary_path)
            except OSError:
                pass
            self.cache_status.set_text("已有缓存清理请求正在处理，请稍候。")
            self.clear_cache_button.set_sensitive(False)
            return
        except OSError as exc:
            self.cache_status.set_text("无法提交清理请求：" + str(exc))
            return
        self._restart_for_cache_request(request_id)

    def _restart_for_cache_request(self, request_id):
        parent = self.parent_window
        if parent is not None:
            application = parent.get_application()
            if isinstance(application, SettingsApplication):
                application.request_cache_clear(request_id)
            # Destroy every GTK window before the supervisor stops Chromium.
            parent.destroy()
        else:
            self.destroy()

    def save(self, _button):
        try:
            value = validate_settings_address('kiosk', self.entry.get_text())
        except RuntimeError as error:
            self.error.set_text(str(error))
            return
        try:
            with open("/var/lib/screen-kiosk/kiosk-url", "w", encoding="utf-8") as url_file:
                url_file.write(value + "\n")
        except OSError as exc:
            self.error.set_text("保存失败：" + str(exc))
            return
        parent = self.parent_window
        if parent is not None:
            application = parent.get_application()
            if isinstance(application, SettingsApplication):
                application.request_browser_restart()
            # End the whole settings tree before restarting Chromium.  The
            # owning application performs that restart only after app.run()
            # returns, so no settings window can survive beneath the kiosk.
            parent.destroy()
        else:
            self.destroy()


class BrowserMaintenancePage(UrlEditor):
    def __init__(self, parent):
        SettingsPage.__init__(self)
        self.set_transient_for(parent)
        self.parent_window = self.host or parent
        self.set_title("浏览器维护")
        panel = Gtk.Box(orientation=Gtk.Orientation.VERTICAL, spacing=12)
        panel.get_style_context().add_class('dialog-panel'); self.add(panel)
        maintenance = Gtk.Box(orientation=Gtk.Orientation.VERTICAL, spacing=8)
        maintenance.set_margin_top(18)
        maintenance.get_style_context().add_class("browser-maintenance")
        maintenance_title = Gtk.Label(label="浏览器维护")
        maintenance_title.set_xalign(0)
        maintenance_title.get_style_context().add_class("form-label")
        maintenance.pack_start(maintenance_title, False, False, 0)
        maintenance_text = Gtk.Label(label="清理缓存的网页资源，保留登录状态和网站本地配置。画面会短暂中断。")
        maintenance_text.set_xalign(0)
        maintenance_text.set_line_wrap(True)
        maintenance_text.get_style_context().add_class("dialog-text")
        maintenance.pack_start(maintenance_text, False, False, 0)
        self.cache_status = Gtk.Label()
        self.cache_status.set_xalign(0)
        self.cache_status.set_line_wrap(True)
        self.cache_status.get_style_context().add_class("dialog-text")
        maintenance.pack_start(self.cache_status, False, False, 0)
        self.clear_cache_button = Gtk.Button(label="清理网页缓存并重新加载")
        self.clear_cache_button.get_style_context().add_class("secondary-button")
        self.clear_cache_button.set_halign(Gtk.Align.START)
        self.clear_cache_button.connect("clicked", self.clear_cache)
        maintenance.pack_start(self.clear_cache_button, False, False, 0)
        panel.pack_start(maintenance, False, False, 0)
        if parent is not None:
            application = parent.get_application()
            result_id = getattr(application, "cache_result_id", "")
            if result_id:
                self.show_cache_result(result_id)

        back = Gtk.Button(label='返回')
        back.get_style_context().add_class('secondary-button')
        back.connect('clicked', lambda *_: self.destroy())
        panel.pack_end(back, False, False, 0)


def wifi_device(*, check=False):
    result = subprocess.run(
        ["nmcli", "-t", "-f", "DEVICE,TYPE", "device", "status"],
        capture_output=True,
        text=True,
        timeout=8,
        check=check,
    )
    for line in result.stdout.splitlines():
        device, _, kind = line.partition(":")
        if kind == "wifi" and device:
            return device
    return ""


def _is_infrastructure_wifi_mode(mode):
    """Accept standard infrastructure profiles, whose default mode is empty."""
    return mode in ("", "infrastructure")


class ActiveWifiProfile(NamedTuple):
    uuid: str
    mode: str


def active_wifi_profile(device):
    try:
        active = subprocess.run(
            ["nmcli", "--escape", "no", "-g",
             "GENERAL.TYPE,GENERAL.CON-UUID", "device", "show", device],
            capture_output=True, text=True, timeout=3, check=False,
        )
        fields = active.stdout.rstrip("\n").split("\n")
        if active.returncode or len(fields) != 2:
            return None
        kind, profile_uuid = fields
        if kind != "wifi" or profile_uuid in ("", "--"):
            return None
        mode = subprocess.run(
            ["nmcli", "-g", "802-11-wireless.mode", "connection", "show", "uuid", profile_uuid],
            capture_output=True, text=True, timeout=3, check=False,
        )
    except (OSError, subprocess.TimeoutExpired):
        return None
    if mode.returncode:
        return None
    return ActiveWifiProfile(profile_uuid, mode.stdout.strip())


class WifiLink(NamedTuple):
    state: str
    uuid: str = ''
    ssid: str = ''


def read_wifi_link(device):
    """Read the live device state without using scan or connection job results."""
    try:
        device = device or wifi_device(check=True)
        if not device:
            return WifiLink('missing')
        status = subprocess.run(
            ['nmcli', '-t', '--escape', 'no', '-f', 'GENERAL.STATE,GENERAL.CON-UUID,IP4.ADDRESS',
             'device', 'show', device],
            capture_output=True, text=True, timeout=3, check=True,
        )
        fields = dict(line.split(':', 1) for line in status.stdout.splitlines() if ':' in line)
        state = int(fields.get('GENERAL.STATE', '').partition(' ')[0])
        profile_uuid = fields.get('GENERAL.CON-UUID', '')
        if profile_uuid == '--':
            profile_uuid = ''
        if 40 <= state <= 60:
            return WifiLink('connecting', profile_uuid)
        if 70 <= state <= 90:
            return WifiLink('configuring', profile_uuid)
        if state == 110:
            return WifiLink('disconnecting')
        if state != 100:
            return WifiLink('disconnected' if state else 'unknown')
        if not profile_uuid:
            return WifiLink('unknown')
        profile = subprocess.run(
            ['nmcli', '--escape', 'no', '-g', '802-11-wireless.mode,802-11-wireless.ssid',
             'connection', 'show', 'uuid', profile_uuid],
            capture_output=True, text=True, timeout=3, check=True,
        )
        mode, ssid = profile.stdout.removesuffix('\n').split('\n', 1)
        if mode == 'ap':
            return WifiLink('hotspot')
        if not _is_infrastructure_wifi_mode(mode):
            return WifiLink('disconnected')
        ipv4 = any(usable_wifi_ipv4(value) for key, value in fields.items() if key.startswith('IP4.ADDRESS['))
        return WifiLink('connected' if ipv4 else 'no_ipv4', profile_uuid, ssid)
    except (OSError, subprocess.SubprocessError, ValueError):
        return WifiLink('unknown')


def usable_wifi_ipv4(value):
    try:
        address = ipaddress.IPv4Interface(value).ip
    except ValueError:
        return False
    return not (address.is_link_local or address.is_loopback or address.is_multicast
                or address.is_unspecified or int(address) == 0xFFFFFFFF)


def wait_for_wifi_operation(operation, closed, on_progress=None):
    token = operation.get('token')
    if not token:
        raise RuntimeError('无法读取此次 Wi-Fi 操作的状态。')
    deadline = time.monotonic() + max(0, operation.get('expiresInSeconds', 90)) + 270
    endpoint = 'network/confirm?token=' + quote(token, safe='')
    stage = None
    while not closed():
        result = operation.get('result')
        if result == 'connected':
            return None
        if result in ('forgotten', 'rolled_back'):
            return operation
        if result:
            raise RuntimeError(operation.get('message') or '网络操作未完成。请查看当前网络状态。')
        next_stage = (operation.get('operationStatus'), operation.get('confirmationRequired'))
        if on_progress is not None and operation.get('pending') and next_stage != stage:
            stage = next_stage
            on_progress(operation)
        if operation.get('pending') and operation.get('confirmationRequired') and operation.get('operationStatus') != 'recovering':
            return operation
        if not operation.get('pending') or time.monotonic() >= deadline:
            raise RuntimeError('无法确认 Wi-Fi 连接结果，请查看当前网络状态。')
        try:
            operation = terminal_network_request(endpoint, timeout=5)
        except (OSError, RuntimeError, ValueError):
            pass
        time.sleep(1)
    return None


class PasswordEditor(Gtk.Box):
    def __init__(self, parent, ssid, device, manual=False, secured=True, profile_uuid=None, replace_password=False):
        super().__init__(orientation=Gtk.Orientation.VERTICAL)
        self.ssid, self.device, self.parent_window = ssid, device, parent
        self.manual, self.secured = manual, secured
        self.profile_uuid = profile_uuid
        self.replace_password = replace_password
        self.confirmation = None
        self._closed = False
        self.connect('destroy', lambda *_: setattr(self, '_closed', True))
        self.get_style_context().add_class("wifi-inline-editor")
        self.form = panel = Gtk.Box(orientation=Gtk.Orientation.VERTICAL, spacing=6)
        self.pack_start(panel, False, False, 0)
        if profile_uuid and not replace_password:
            notice = Gtk.Label(label="此网络已保存，可以直接连接。", xalign=0)
            notice.get_style_context().add_class("hint")
            panel.pack_start(notice, False, False, 0)
        ssid_label = Gtk.Label(label='网络名称（SSID）'); ssid_label.set_xalign(0)
        ssid_label.get_style_context().add_class('form-label')
        ssid_label.set_no_show_all(not manual); ssid_label.set_visible(manual)
        panel.pack_start(ssid_label, False, False, 0)
        self.ssid_entry = Gtk.Entry()
        self.ssid_entry.set_placeholder_text("网络名称（SSID）")
        self.ssid_entry.get_style_context().add_class("form-entry")
        self.ssid_entry.set_no_show_all(not manual)
        self.ssid_entry.set_visible(manual)
        panel.pack_start(self.ssid_entry, False, False, 0)
        self.security_box = Gtk.Box(spacing=16)
        self.secured_button = Gtk.RadioButton.new_with_label_from_widget(None, "需要密码")
        self.open_button = Gtk.RadioButton.new_with_label_from_widget(self.secured_button, "开放网络")
        self.security_box.pack_start(self.secured_button, False, False, 0)
        self.security_box.pack_start(self.open_button, False, False, 0)
        self.security_box.set_no_show_all(not manual)
        self.security_box.set_visible(manual)
        panel.pack_start(self.security_box, False, False, 0)
        self.password_label = Gtk.Label(label='Wi-Fi 密码'); self.password_label.set_xalign(0)
        self.password_label.get_style_context().add_class('form-label')
        panel.pack_start(self.password_label, False, False, 0)
        self.entry = Gtk.Entry()
        self.entry.set_placeholder_text('输入 Wi-Fi 密码')
        self.entry.set_visibility(False)
        self.entry.connect('activate', self.connect_wifi)
        self.entry.get_style_context().add_class("form-entry")
        self.entry.get_style_context().add_class("wifi-password-entry")
        panel.pack_start(self.entry, False, False, 0)
        self.secured_button.set_active(secured)
        self.open_button.set_active(not secured)
        self.secured_button.connect("toggled", self.security_changed)
        self.security_changed()
        self.error = Gtk.Label()
        self.error.set_xalign(0)
        self.error.set_line_wrap(True)
        self.error.set_no_show_all(True)
        self.error.get_style_context().add_class("error-text")
        panel.pack_start(self.error, False, False, 0)
        footer = Gtk.Box(orientation=Gtk.Orientation.HORIZONTAL, spacing=10)
        footer.set_halign(Gtk.Align.END)
        cancel = Gtk.Button(label="取消")
        cancel.get_style_context().add_class("secondary-button")
        cancel.connect("clicked", lambda *_: parent.dismiss_password_editor())
        connect = Gtk.Button(label="使用新密码连接" if replace_password else "重新连接" if profile_uuid else "连接")
        connect.get_style_context().add_class("primary-button")
        connect.connect("clicked", self.connect_wifi)
        self.connect_button = connect
        footer.pack_start(cancel, False, False, 0)
        footer.pack_start(connect, False, False, 0)
        pack_settings_actions(panel, footer, at_end=True)

    def security_changed(self, *_args):
        self.secured = self.secured_button.get_active() and (not self.profile_uuid or self.replace_password)
        self.entry.set_no_show_all(not self.secured)
        self.entry.set_visible(self.secured)
        self.password_label.set_no_show_all(not self.secured)
        self.password_label.set_visible(self.secured)
        if not self.secured:
            self.entry.set_text("")

    def show_status(self, text, error=False):
        context = self.error.get_style_context()
        if error:
            context.add_class("error-text")
        else:
            context.remove_class("error-text")
        self.error.set_text(text)
        self.error.set_visible(bool(text))

    def connect_wifi(self, _button):
        if self.parent_window.action_busy:
            return
        if self.manual:
            self.ssid = self.ssid_entry.get_text()
        if not self.ssid or len(self.ssid.encode('utf-8')) > 32 or any(char in self.ssid for char in '\r\n\0'):
            self.show_status("网络名称不能为空，且不能超过 32 字节", error=True)
            return
        password = self.entry.get_text() if self.secured else ""
        if self.secured and not (8 <= len(password.encode('utf-8')) <= 63 or re.fullmatch(r'[0-9a-fA-F]{64}', password)):
            self.show_status("密码应为 8–63 个字符，或 64 位十六进制密钥", error=True)
            return
        profile_uuid = self.profile_uuid
        if self.manual:
            profile_uuid = self.parent_window.saved_ssids.get(self.ssid, {}).get(not self.secured)
        message = "正在连接…"
        if self.replace_password:
            message = "正在使用新密码连接…"
        elif self.profile_uuid:
            message = "正在重新连接…"
        self.parent_window.set_action_busy(True)
        self.parent_window.set_wifi_progress(message, profile_uuid)
        self.form.set_sensitive(False)
        def worker():
            try:
                if profile_uuid:
                    operation = terminal_network_request('network/known-wifi', {
                        'action': 'connect', 'uuid': profile_uuid, 'device': self.device, 'password': password,
                    }, timeout=15)
                else:
                    operation = terminal_network_request('network/apply', {
                        'device': self.device, 'type': 'wifi', 'mode': 'dhcp',
                        'ssid': self.ssid, 'password': password, 'hidden': self.manual,
                        'autoConfirm': True,
                    }, timeout=15)
                confirmation = wait_for_wifi_operation(operation, lambda: self._closed,
                                                       self.parent_window.queue_wifi_progress)
                GLib.idle_add(self._connect_finished, '', confirmation)
            except (OSError, RuntimeError, ValueError) as error:
                GLib.idle_add(self._connect_finished, str(error))
        threading.Thread(target=worker, daemon=True).start()

    def _connect_finished(self, message, operation=None):
        if self._closed:
            return False
        if operation and operation.get('result') == 'rolled_back':
            message, operation = operation.get('message') or '网络接入已恢复。', None
        if message:
            self.parent_window.set_action_busy(False)
            self.parent_window.finish_wifi_progress(message)
            self.form.set_sensitive(True)
            self.show_status(message, error=True)
            self.parent_window.refresh_wifi_status()
            return False
        if operation:
            self.entry.set_text("")
            self.form.set_no_show_all(True)
            self.form.hide()
            self.confirmation = NetworkConfirmationWindow(self, operation, on_done=self.confirmation_finished, inline=True)
            self.pack_start(self.confirmation, False, False, 0)
            self.parent_window.show_password_panel(self.confirmation, self.confirmation.buttons[-1])
            return False
        self.parent_window.set_action_busy(False)
        self.parent_window.finish_wifi_progress()
        self.parent_window.load_networks(connected_ssid=self.ssid, rescan=not self.replace_password)
        return False

    def confirmation_finished(self, confirmed):
        verified = self.confirmation.verified_message
        self.confirmation.destroy()
        self.confirmation = None
        if confirmed:
            return self._connect_finished("")
        self.form.set_no_show_all(False)
        self.form.set_sensitive(True)
        self.parent_window.set_action_busy(False)
        message = verified or "网络配置已恢复。"
        self.parent_window.finish_wifi_progress(message)
        self.parent_window.refresh_wifi_status()
        self.show_status(message)
        self.parent_window.show_password_panel(self.form, self.entry if self.secured else self.connect_button)
        return False


class WifiChooser(SettingsPage):
    scroll_page = False

    def active_window(self):
        if self.saved_window.get_visible():
            return self.saved_window
        return self

    def __init__(self, parent):
        super().__init__()
        self.parent_window = parent
        self._closed = False
        self.scan_busy = False
        self.scan_queued = False
        self.action_busy = False
        self.parameters_loading = False
        self.pending_confirmation = None
        self.password_editor = None
        self.selected_wifi_row = None
        self.password_editor_button = None
        self.wifi_progress_uuid = None
        self.wifi_progress_active = False
        self.wifi_link = None
        self.wifi_link_poll_busy = False
        self.set_title("Wi-Fi")
        self.set_default_size(520, 520)
        self.set_position(Gtk.WindowPosition.CENTER)
        self.set_resizable(False)
        self.set_decorated(False)
        self.set_type_hint(Gdk.WindowTypeHint.DIALOG)
        self.set_transient_for(parent)
        self.set_modal(False)
        self.get_style_context().add_class("dialog-window")
        make_rounded_window(self, radius=20, inset=0)
        panel = Gtk.Box(orientation=Gtk.Orientation.VERTICAL, spacing=0)
        panel.get_style_context().add_class("dialog-panel")
        self.pack_start(panel, True, True, 0)
        heading = Gtk.Box(orientation=Gtk.Orientation.HORIZONTAL, spacing=10)
        title = Gtk.Label(label="Wi-Fi")
        title.set_xalign(0)
        title.get_style_context().add_class("dialog-title")
        heading.pack_start(title, True, True, 0)
        self.saved_button = Gtk.Button(label="已保存网络")
        self.saved_button.get_style_context().add_class("wifi-action")
        self.saved_button.connect("clicked", self.open_saved_networks)
        heading.pack_end(self.saved_button, False, False, 0)
        self.parameters_button = Gtk.Button(label="无线网络参数")
        self.parameters_button.get_style_context().add_class("wifi-action")
        self.parameters_button.connect("clicked", self.open_wifi_config)
        heading.pack_end(self.parameters_button, False, False, 0)
        panel.pack_start(heading, False, False, 0)
        self.current_connection_label = Gtk.Label(label="正在读取 Wi-Fi 状态…")
        self.current_connection_label.set_xalign(0)
        self.current_connection_label.set_ellipsize(3)
        self.current_connection_label.set_max_width_chars(48)
        self.current_connection_label.set_margin_top(14)
        self.current_connection_label.get_style_context().add_class("wifi-current")
        panel.pack_start(self.current_connection_label, False, False, 0)
        nearby_title = Gtk.Label(label="附近的网络")
        nearby_title.set_xalign(0)
        nearby_title.set_margin_top(16)
        nearby_title.get_style_context().add_class("form-label")
        panel.pack_start(nearby_title, False, False, 0)
        self.status = Gtk.Label(label="正在扫描附近的 Wi‑Fi…")
        self.status.set_xalign(0)
        self.status.set_line_wrap(True)
        self.status.set_max_width_chars(46)
        self.status.set_margin_top(5)
        self.status.get_style_context().add_class("hint")
        panel.pack_start(self.status, False, False, 0)
        self.nearby_box = Gtk.Box(orientation=Gtk.Orientation.VERTICAL, spacing=8)
        self.saved_ssids = {}
        self.network_details = {}
        self.device = ''
        nearby_scroll = Gtk.ScrolledWindow()
        nearby_scroll.set_policy(Gtk.PolicyType.NEVER, Gtk.PolicyType.AUTOMATIC)
        nearby_scroll.set_margin_top(10)
        nearby_scroll.get_style_context().add_class("network-scroll")
        nearby_scroll.add(self.nearby_box)
        self.nearby_box.set_focus_vadjustment(nearby_scroll.get_vadjustment())
        panel.pack_start(nearby_scroll, True, True, 0)
        footer = Gtk.Box(orientation=Gtk.Orientation.HORIZONTAL)
        footer.set_halign(Gtk.Align.END)
        self.scan_button = Gtk.Button(label="重新扫描")
        self.scan_button.get_style_context().add_class("wifi-action")
        self.scan_button.connect("clicked", lambda *_: self.load_networks())
        footer.set_spacing(10)
        self.manual_button = Gtk.Button(label="其他网络…")
        self.manual_button.get_style_context().add_class("wifi-action")
        self.manual_button.connect("clicked", lambda *_: self.select_network(None, '', self.device, manual=True))
        self.manual_button.set_sensitive(False)
        footer.pack_start(self.manual_button, False, False, 0)
        footer.pack_start(self.scan_button, False, False, 0)
        close = Gtk.Button(label="返回")
        close.get_style_context().add_class("wifi-action")
        close.connect("clicked", lambda *_: self.destroy())
        footer.pack_start(close, False, False, 0)
        pack_settings_actions(panel, footer, at_end=True)
        self.saved_window = SavedWifiWindow(self)
        self.connect("delete-event", close_window)
        self.connect("destroy", self.on_destroy)
        GLib.idle_add(self.load_networks)
        self.status_poll_busy = False
        self.saved_snapshot = None
        self.saved_read_failed = False
        self.wifi_status_poll = GLib.timeout_add_seconds(6, self.refresh_wifi_status)
        self.wifi_link_poll = GLib.timeout_add(1000, self.refresh_live_wifi_status)
        GLib.idle_add(self.read_initial_wifi_status)

    def read_initial_wifi_status(self):
        self.refresh_live_wifi_status()
        return False

    def refresh_live_wifi_status(self):
        if self._closed:
            return False
        if self.wifi_link_poll_busy or not (self.get_visible() or self.saved_window.get_visible()):
            return True
        self.wifi_link_poll_busy = True
        device = self.device

        def worker():
            GLib.idle_add(self.finish_live_wifi_status, device, read_wifi_link(device))

        threading.Thread(target=worker, daemon=True).start()
        return True

    def finish_live_wifi_status(self, device, link):
        self.wifi_link_poll_busy = False
        if self._closed or (device and self.device and device != self.device) or link == self.wifi_link:
            return False
        self.wifi_link = link
        if link.state == 'connected':
            message = '已连接：' + link.ssid if link.ssid else 'Wi-Fi 已连接'
        else:
            message = {
                'missing': '未检测到无线网卡',
                'unknown': '暂无法读取 Wi-Fi 连接状态',
                'disconnected': '尚未连接 Wi-Fi',
                'connecting': '正在接入 Wi-Fi…',
                'configuring': '正在获取 Wi-Fi 地址…',
                'no_ipv4': 'Wi-Fi 已接入，暂无可用 IPv4 地址',
                'disconnecting': '正在断开 Wi-Fi…',
                'hotspot': '尚未连接 Wi-Fi（维护热点已开启）',
            }[link.state]
        self.current_connection_label.set_text(message)
        self.update_nearby_status()
        for row in self.saved_window.rows.values():
            if row._wifi_profile is not None:
                self.update_saved_row(row, row._wifi_profile)
        return False

    def refresh_wifi_status(self):
        if self._closed:
            return False
        if self.action_busy or self.scan_busy or self.status_poll_busy or not self.device:
            return True
        self.status_poll_busy = True
        device, snapshot = self.device, self.saved_snapshot
        def worker():
            try:
                saved = terminal_network_request('network/known-wifi?device=' + quote(device, safe=''), timeout=10)['networks']
            except (OSError, RuntimeError, ValueError, KeyError):
                saved = None
            GLib.idle_add(self.finish_wifi_status_refresh, device, snapshot, saved)
        threading.Thread(target=worker, daemon=True).start()
        return True

    def finish_wifi_status_refresh(self, device, snapshot, saved):
        self.status_poll_busy = False
        if self._closed or self.scan_busy or self.action_busy or self.device != device or self.saved_snapshot is not snapshot:
            return False
        if saved is None:
            return False
        if saved != snapshot or self.saved_window.rows.keys() != {item['uuid'] for item in saved}:
            active = next((item for item in saved if item.get('active') and item.get('device', device) == device), {})
            self.show_saved_networks(device, saved, active.get('uuid', ''))
        if self.saved_read_failed:
            self.saved_read_failed = False
            self.saved_window.status.set_text('已保存网络列表已更新。')
        return False

    def update_nearby_status(self, active_ssid=None):
        if self.wifi_link is not None:
            active_ssid = self.wifi_link.ssid if self.wifi_link.state in ('connected', 'no_ipv4') else None
        for row in self.nearby_box.get_children():
            if hasattr(row, '_wifi_meta'):
                name, meta, tags = row._wifi_meta
                meta.set_text(' · '.join(tags + (['已保存'] if name in self.saved_ssids else []) +
                                         (['当前连接'] if name == active_ssid else [])))

    def set_wifi_progress(self, message, profile_uuid=None):
        self.wifi_progress_uuid = profile_uuid
        self.wifi_progress_active = True
        self.status.set_text(message)
        self.saved_window.status.set_text(message)
        if self.password_editor is not None and not self.password_editor.confirmation:
            self.password_editor.show_status(message)

    def finish_wifi_progress(self, message=''):
        if self.wifi_progress_active:
            self.wifi_progress_uuid = None
            self.wifi_progress_active = False
            self.saved_snapshot = None
        if message:
            self.status.set_text(message)
            self.saved_window.status.set_text(message)

    def queue_wifi_progress(self, operation):
        GLib.idle_add(self.update_wifi_operation_progress, operation)

    def update_wifi_operation_progress(self, operation):
        if self._closed or not self.wifi_progress_active:
            return False
        if operation.get('operationStatus') == 'recovering':
            self.set_wifi_progress('正在恢复网络接入…', self.wifi_progress_uuid)
        elif operation.get('pending') and operation.get('confirmationRequired') and not operation.get('applying'):
            self.set_wifi_progress('等待确认网络更改…', self.wifi_progress_uuid)
        return False

    def open_saved_networks(self, *_args):
        if self._closed or self.action_busy:
            return
        self.saved_window.set_modal(True)
        self.saved_window.show_all()
        self.saved_window.present()

    def open_wifi_config(self, *_args):
        if self._closed or self.action_busy or self.parameters_loading or not self.get_visible():
            return
        self.parameters_loading = True
        self.parameters_button.set_sensitive(False)

        def worker():
            try:
                device = wifi_device(check=True)
                if not device:
                    GLib.idle_add(self.wifi_config_loaded, None, '没有可用网卡', '未检测到无线网卡。')
                    return
                result = terminal_network_request('network/known-wifi?device=' + quote(device, safe=''), timeout=6)
                profiles = result['networks']
                profile = active_wifi_profile(device)
                active_uuid = profile.uuid if profile and _is_infrastructure_wifi_mode(profile.mode) else ''
            except (OSError, RuntimeError, ValueError, KeyError, subprocess.SubprocessError):
                GLib.idle_add(self.wifi_config_loaded, None, '无法读取 Wi‑Fi 配置', '请稍后重新打开无线网络参数。')
                return
            GLib.idle_add(self.wifi_config_loaded, (device, profiles, active_uuid, result.get('ipDraft')))

        threading.Thread(target=worker, daemon=True).start()

    def wifi_config_loaded(self, config, title='', message=''):
        self.parameters_loading = False
        if self._closed:
            return False
        self.parameters_button.set_sensitive(not self.action_busy)
        if self.action_busy or not self.get_visible():
            return False
        if config is None:
            InfoWindow(self, title, message, error=True).show_all()
        else:
            NetworkConfigWindow(self, *config).show_all()
        return False

    def load_networks(self, connected_ssid=None, *, rescan=True):
        if self._closed or self.action_busy:
            return False
        if self.scan_busy:
            self.scan_queued = self.scan_queued or rescan
            return False
        self.dismiss_password_editor(restore_focus=False)
        self.scan_busy = True
        self.scan_button.set_sensitive(False)
        self.manual_button.set_sensitive(False)
        self.saved_window.refresh_button.set_sensitive(False)
        self._set_saved_actions_sensitive(False)
        for row in self.nearby_box.get_children():
            row.set_sensitive(False)
        cached = None
        message = ""
        if connected_ssid is not None:
            message = "“%s”的连接操作已完成。" % connected_ssid
        if rescan and connected_ssid is None:
            self.status.set_text("正在扫描附近的 Wi‑Fi…")
        else:
            cached = list(self.network_details.values())
            self.status.set_text(message or '正在刷新已保存的网络…')
        threading.Thread(target=self.scan_networks, args=(cached, message), daemon=True).start()
        return False

    def scan_networks(self, cached=None, message=""):
        device_error = ''
        saved_message = message if cached is not None else ''
        try:
            device = wifi_device(check=True)
        except (OSError, subprocess.SubprocessError):
            device, device_error = '', '暂无法读取无线网卡状态。'
        query = '?device=' + quote(device, safe='') if device else ''
        try:
            saved = terminal_network_request('network/known-wifi' + query, timeout=10)['networks']
        except (OSError, RuntimeError, ValueError, KeyError) as error:
            saved, saved_message = None, '无法读取已保存网络：' + str(error)
        active = next((item for item in (saved or []) if item.get('active') and item.get('device', device) == device), {})
        active_uuid = active.get('uuid', '')
        if saved is not None:
            GLib.idle_add(self.show_saved_networks, device, saved, active_uuid)
        if not device:
            names, message = [], device_error or '未检测到可用的 Wi‑Fi 设备'
        elif cached is None:
            try:
                result = terminal_network_request('network/wifi' + query, timeout=25)
                names = [{'ssid': item['ssid'], 'signal': int(item['signal']), 'security': item['security'],
                          'active': item['ssid'] == active.get('ssid')} for item in result['networks']]
                message = result.get('message') or ('' if names else '没有扫描到 Wi-Fi，请稍后重试。')
            except (OSError, RuntimeError, ValueError, KeyError) as error:
                names, message = [], '无法读取附近网络：' + str(error)
        else:
            names = [dict(item, active=item['ssid'] == active.get('ssid')) for item in cached]
        GLib.idle_add(self.finish_scan, device, names, saved, active_uuid, message, saved_message)
        try:
            operation = terminal_network_request('network/confirm', timeout=5)
        except (OSError, RuntimeError, ValueError):
            return
        if operation.get('pending') and operation.get('token'):
            GLib.idle_add(self.resume_network_operation, operation)

    def show_saved_networks(self, device, saved, active_uuid):
        if self._closed:
            return False
        self.saved_snapshot = saved
        self.device = device
        self.manual_button.set_sensitive(bool(device) and not self.action_busy and not self.scan_busy)
        self.saved_button.set_label("已保存网络（%d）" % len(saved))
        active_name = next((item['ssid'] for item in saved if item['uuid'] == active_uuid), '')
        self.saved_ssids.clear()
        for profile in saved:
            profile_uuid, name = profile['uuid'], profile['ssid']
            if name:
                by_security = self.saved_ssids.setdefault(name, {})
                is_open = bool(profile.get('open'))
                if profile_uuid == active_uuid:
                    by_security[is_open] = profile_uuid
                else:
                    by_security.setdefault(is_open, profile_uuid)
        self.update_nearby_status(active_name or None)
        manager = self.saved_window
        list_box = manager.list_box
        if manager.inline_panel is not None or self.password_editor is not None and self.password_editor.get_parent() is list_box:
            # Refresh the labels without destroying the row and its active editor.
            for profile in saved:
                row = manager.rows.get(profile['uuid'])
                if row is not None:
                    self.update_saved_row(row, profile)
                    row.set_sensitive(True)
            for profile_uuid in manager.rows.keys() - {profile['uuid'] for profile in saved}:
                row = manager.rows[profile_uuid]
                row._wifi_profile = None
                row._wifi_label.set_text(row._wifi_name + ' · 已移除')
                row.set_sensitive(False)
            return False
        for child in list_box.get_children():
            child.destroy()
        manager.rows.clear()
        for profile in saved:
            self._add_saved_row(profile, device)
        list_box.show_all()
        if not saved:
            empty = Gtk.Label(label="没有已保存的 Wi‑Fi 网络")
            empty.set_xalign(0)
            empty.get_style_context().add_class("option-text")
            list_box.pack_start(empty, False, False, 4)
            empty.show()
        return False

    def finish_scan(self, device, names, saved, active_uuid, message, saved_message=''):
        if self._closed:
            return False
        self.scan_busy = False
        self.scan_button.set_sensitive(not self.action_busy)
        self.saved_window.refresh_button.set_sensitive(not self.action_busy)
        if saved is not None:
            self.show_saved_networks(device, saved, active_uuid)
        else:
            self.device = device
            self.manual_button.set_sensitive(bool(device) and not self.action_busy)
            self._set_saved_actions_sensitive(not self.action_busy)
        self.saved_read_failed = saved is None
        if message:
            self.status.set_text(message)
        else:
            self.status.set_text('选择附近网络进行连接。连接成功后自动保存。')
        self.saved_window.status.set_text(saved_message or "已保存网络列表已更新。")
        self.network_details = {}
        for row in self.nearby_box.get_children():
            row.destroy()
        for item in names:
            item = {'ssid': item, 'signal': None, 'security': None, 'active': False} if isinstance(item, str) else item
            name = item['ssid']
            self.network_details[name] = item
            button = Gtk.Button()
            button.set_halign(Gtk.Align.FILL)
            button.get_style_context().add_class("wifi-nearby-row")
            content = Gtk.Box(orientation=Gtk.Orientation.HORIZONTAL)
            content.get_style_context().add_class("option-content")
            label = Gtk.Label(label=name)
            label.set_xalign(0)
            label.set_ellipsize(3)
            label.get_style_context().add_class("option-title")
            text_box = Gtk.Box(orientation=Gtk.Orientation.VERTICAL, spacing=4)
            text_box.pack_start(label, False, False, 0)
            tags = []
            if item.get('signal') is not None:
                tags.append('信号 %s%%' % item['signal'])
            tags.append(item.get('security') or '开放网络')
            meta = Gtk.Label()
            button._wifi_meta = (name, meta, tags)
            meta.set_xalign(0)
            meta.get_style_context().add_class('hint')
            meta_row = Gtk.Box(orientation=Gtk.Orientation.HORIZONTAL, spacing=6)
            security = str(item.get('security') or '').strip()
            secured = bool(security and security.lower() not in ('open', 'none', '无', '开放') and not re.fullmatch(r'[-–—]+', security))
            if secured:
                lock = Gtk.Image.new_from_pixbuf(wifi_lock_pixbuf())
                lock.set_tooltip_text('加密网络')
                meta_row.pack_start(lock, False, False, 0)
            meta_row.pack_start(meta, False, False, 0)
            text_box.pack_start(meta_row, False, False, 0)
            content.pack_start(text_box, True, True, 0)
            button.add(content)
            button.connect("clicked", self.select_network, name, device, False, secured or item.get('security') is None)
            self.nearby_box.pack_start(button, False, False, 0)
        self.update_nearby_status(next((item['ssid'] for item in self.network_details.values() if item.get('active')), None))
        self.nearby_box.show_all()
        if self.scan_queued:
            self.scan_queued = False
            GLib.idle_add(self.load_networks)
        return False

    def update_saved_row(self, row, profile):
        row._wifi_profile = profile
        active = bool(profile.get('active'))
        attached = active or bool(profile.get('device'))
        status = '已连接' if active else '等待 Wi-Fi 地址' if attached else '已保存'
        link = self.wifi_link
        if link is not None:
            if link.state == 'unknown':
                attached = getattr(row, '_wifi_attached', attached)
                status = '状态暂不可用'
            else:
                attached = profile['uuid'] == link.uuid
                status = {
                    'connected': '已连接',
                    'no_ipv4': '已接入，暂无可用 IPv4',
                    'connecting': '正在接入 Wi-Fi',
                    'configuring': '正在获取地址',
                }[link.state] if attached else '已保存'
        row._wifi_attached = attached
        row._wifi_label.set_text(' · '.join((row._wifi_name, status,
                                            '自动连接' if profile.get('autoconnect') else '手动连接')))
        row._wifi_connect.set_label('重新连接' if attached else '连接')

    def _add_saved_row(self, profile, device):
        profile_uuid, name = profile['uuid'], profile['ssid']
        row = Gtk.Box(orientation=Gtk.Orientation.HORIZONTAL, spacing=6)
        row.get_style_context().add_class("wifi-row")
        label = Gtk.Label()
        label.set_xalign(0)
        label.set_ellipsize(3)
        label.get_style_context().add_class("option-title")
        row.pack_start(label, True, True, 8)
        connect = Gtk.Button()
        connect.get_style_context().add_class("wifi-action")
        connect._wifi_available = bool(device)
        connect.set_sensitive(connect._wifi_available and not self.scan_busy and not self.action_busy)
        connect.connect("clicked", self.activate_saved, profile_uuid, name)
        row.pack_start(connect, False, False, 0)
        if profile.get('canReplacePassword'):
            edit = Gtk.Button(label='重新输入密码')
            edit.get_style_context().add_class('wifi-action')
            edit._wifi_available = bool(device)
            edit.set_sensitive(edit._wifi_available and not self.scan_busy and not self.action_busy)
            edit.connect('clicked', self.edit_saved_password, profile_uuid, name)
            row.pack_start(edit, False, False, 0)
        forget = Gtk.Button(label="忘记")
        forget.get_style_context().add_class("wifi-action")
        forget._wifi_available = True
        forget.set_sensitive(not self.scan_busy and not self.action_busy)
        forget.connect("clicked", self.confirm_forget, profile_uuid, name)
        row.pack_start(forget, False, False, 0)
        row._wifi_name, row._wifi_label, row._wifi_connect = name, label, connect
        self.update_saved_row(row, profile)
        self.saved_window.rows[profile_uuid] = row
        self.saved_window.list_box.pack_start(row, False, False, 0)

    def confirm_forget(self, _button, profile_uuid, name):
        if self._closed or self.scan_busy or self.action_busy:
            return
        row = self.saved_window.rows.get(profile_uuid)
        if row is None:
            return
        active = row._wifi_attached
        warning = ('忘记“%s”会断开该 Wi-Fi。终端会检查其他接入，并尝试其他已保存网络或开启维护热点。仍要忘记吗？' if active else
                   '忘记 Wi-Fi“%s”？终端将不再自动连接此网络。') % name
        self.dismiss_password_editor(restore_focus=False)
        panel = Gtk.Box(orientation=Gtk.Orientation.VERTICAL, spacing=8)
        panel.get_style_context().add_class('wifi-inline-editor')
        label = Gtk.Label(label=warning, xalign=0)
        label.set_line_wrap(True)
        label.set_max_width_chars(42)
        panel.pack_start(label, False, False, 0)
        actions = Gtk.Box(spacing=10)
        actions.set_halign(Gtk.Align.END)
        cancel = Gtk.Button(label="取消")
        cancel.get_style_context().add_class('secondary-button')
        cancel.connect('clicked', lambda *_: self.saved_window.dismiss_inline())
        confirm = Gtk.Button(label="忘记网络")
        confirm.get_style_context().add_class('primary-button')
        def accepted(*_args):
            self.saved_window.dismiss_inline(restore_focus=False)
            self._run_profile_action('forget', profile_uuid, name, confirm_active=active)
        confirm.connect('clicked', accepted)
        actions.pack_start(cancel, False, False, 0)
        actions.pack_start(confirm, False, False, 0)
        pack_settings_actions(panel, actions)
        self.saved_window.show_inline(row, panel, cancel, _button)

    def activate_saved(self, _button, profile_uuid, name):
        self._run_profile_action('connect', profile_uuid, name)

    def edit_saved_password(self, _button, profile_uuid, name):
        row = self.saved_window.rows.get(profile_uuid)
        if row is not None:
            self.select_network(_button, name, self.device, profile_uuid=profile_uuid, replace_password=True, saved_row=row)

    def _run_profile_action(self, action, profile_uuid, name, *, confirm_active=False):
        if self._closed or self.action_busy:
            return
        self.dismiss_password_editor(restore_focus=False)
        self.saved_window.dismiss_inline(restore_focus=False)
        self.set_action_busy(True)
        row = self.saved_window.rows.get(profile_uuid)
        message = ('正在重新连接…' if row is not None and row._wifi_attached else '正在连接…') if action == 'connect' else '正在忘记…'
        self.set_wifi_progress(message, profile_uuid)
        device = self.device
        def worker():
            try:
                body = {'action': action, 'uuid': profile_uuid}
                if action == 'forget':
                    body['confirmActive'] = confirm_active
                elif device:
                    body['device'] = device
                result = terminal_network_request('network/known-wifi', body, timeout=15)
                confirmation = wait_for_wifi_operation(result, lambda: self._closed,
                                                       self.queue_wifi_progress) if result.get('pending') else None
                GLib.idle_add(self._profile_action_done, action, '', name, confirmation)
            except (OSError, RuntimeError, ValueError) as error:
                GLib.idle_add(self._profile_action_done, action, str(error))
        threading.Thread(target=worker, daemon=True).start()

    def _profile_action_done(self, action, message, name=None, confirmation=None):
        if self._closed:
            return False
        if confirmation and confirmation.get('pending'):
            self.show_network_confirmation(confirmation)
            return False
        self.set_action_busy(False)
        if confirmation:
            message = confirmation.get('message', '')
        if action == 'forget' and not message:
            message = '已忘记“%s”。' % name if name is not None else '已忘记网络。'
        self.finish_wifi_progress(message)
        if message:
            self.refresh_wifi_status()
        else:
            self.load_networks(connected_ssid=name, rescan=False)
        return False

    def resume_network_operation(self, operation):
        if self._closed or self.action_busy:
            return False
        self.set_action_busy(True)
        action = 'forget' if operation.get('kind') == 'forget' else 'connect'
        if operation.get('operationStatus') == 'recovering':
            self.set_wifi_progress('正在恢复网络接入…')
        elif operation.get('confirmationRequired') and not operation.get('applying'):
            self.set_wifi_progress('等待确认网络更改…')
        else:
            self.set_wifi_progress('正在忘记…' if action == 'forget' else '正在连接 Wi-Fi…')
        if operation.get('confirmationRequired'):
            self.show_network_confirmation(operation)
            return False
        def worker():
            try:
                confirmation = wait_for_wifi_operation(operation, lambda: self._closed, self.queue_wifi_progress)
                GLib.idle_add(self._profile_action_done, action, '', None, confirmation)
            except (OSError, RuntimeError, ValueError) as error:
                GLib.idle_add(self._profile_action_done, action, str(error))
        threading.Thread(target=worker, daemon=True).start()
        return False

    def show_network_confirmation(self, operation):
        manager = self.saved_window
        row = manager.rows.get(self.wifi_progress_uuid) if manager.get_visible() else None
        owner = self if row is None else manager
        self.pending_confirmation = NetworkConfirmationWindow(owner, operation, on_done=self.network_confirmation_finished,
                                                               inline=row is not None)
        self.pending_confirmation.connect('destroy', self.network_confirmation_closed)
        if row is None:
            self.pending_confirmation.show_all()
        else:
            manager.show_inline(row, self.pending_confirmation, self.pending_confirmation.buttons[0])

    def network_confirmation_closed(self, window):
        if self.pending_confirmation is window:
            self.pending_confirmation = None
            if not self._closed:
                self.set_action_busy(False)
                self.finish_wifi_progress('网络更改仍在等待确认。重新打开 Wi-Fi 可以继续确认。')

    def network_confirmation_finished(self, _confirmed):
        confirmation, self.pending_confirmation = self.pending_confirmation, None
        message = confirmation.verified_message if confirmation else ''
        if confirmation:
            confirmation.destroy()
        self.set_action_busy(False)
        self.finish_wifi_progress(message)
        if message:
            self.refresh_wifi_status()
        else:
            self.load_networks(rescan=False)
        return False

    def on_destroy(self, *_args):
        self._closed = True
        for source in (self.wifi_status_poll, self.wifi_link_poll):
            if source:
                GLib.source_remove(source)
        self.wifi_status_poll = self.wifi_link_poll = 0
        if self.saved_window and not self.saved_window._closed:
            self.saved_window.destroy()

    def set_action_busy(self, busy):
        self.action_busy = busy
        available = not busy and not self.scan_busy
        self.manual_button.set_sensitive(bool(self.device) and available)
        self.scan_button.set_sensitive(available)
        self.saved_window.refresh_button.set_sensitive(available)
        self.saved_button.set_sensitive(not busy)
        self.parameters_button.set_sensitive(not busy and not self.parameters_loading)
        for row in self.nearby_box.get_children():
            if row is not self.password_editor:
                row.set_sensitive(available)
        self._set_saved_actions_sensitive(available)

    def _set_saved_actions_sensitive(self, sensitive):
        if not self.saved_window or self.saved_window._closed:
            return
        for row in self.saved_window.rows.values():
            for action in row.get_children()[1:]:
                action.set_sensitive(
                    sensitive and not self.scan_busy and not self.action_busy
                    and getattr(action, "_wifi_available", True)
                )

    def select_network(self, button, ssid, device, manual=False, secured=True, profile_uuid=None, replace_password=False,
                       saved_row=None):
        if self._closed or self.scan_busy or self.action_busy or not device:
            return
        row = saved_row if saved_row is not None else button
        if self.password_editor is not None and row is not None and self.selected_wifi_row is row:
            self.dismiss_password_editor()
            return
        self.dismiss_password_editor(restore_focus=False)
        self.saved_window.dismiss_inline(restore_focus=False)
        if not manual and not profile_uuid:
            profile_uuid = self.saved_ssids.get(ssid, {}).get(not secured)
        editor = PasswordEditor(self, ssid, device, manual=manual, secured=secured, profile_uuid=profile_uuid, replace_password=replace_password)
        self.password_editor = editor
        self.selected_wifi_row = row
        self.password_editor_button = button
        container = self.nearby_box if saved_row is None else self.saved_window.list_box
        container.pack_start(editor, False, False, 0)
        if row is not None:
            container.reorder_child(editor, container.get_children().index(row) + 1)
            row.get_style_context().add_class("selected")
        focus = editor.ssid_entry if manual else editor.entry if editor.secured else editor.connect_button
        self.show_password_panel(editor, focus)

    def show_password_panel(self, panel, focus):
        self.show_inline_panel(panel, self.password_editor, self.selected_wifi_row, focus)

    def show_inline_panel(self, panel, content, anchor, focus):
        def reveal():
            box = content.get_parent()
            if box is None or not focus.get_mapped():
                return False
            focus.grab_focus()
            adjustment = box.get_focus_vadjustment()
            page_size = adjustment.get_page_size()
            _, top = content.translate_coordinates(box, 0, 0)
            bottom = top + content.get_allocated_height()
            if anchor is not None:
                _, row_top = anchor.translate_coordinates(box, 0, 0)
                if bottom - row_top <= page_size:
                    top = row_top
            if bottom - top > page_size:
                _, top = focus.translate_coordinates(box, 0, 0)
                bottom = top + focus.get_allocated_height()
            adjustment.clamp_page(top, bottom)
            return False

        def allocated(widget, _allocation):
            widget.disconnect(handler)
            # The scroll range is updated after the expanded row is allocated.
            GLib.idle_add(reveal)

        handler = panel.connect('size-allocate', allocated)
        panel.show_all()

    def dismiss_password_editor(self, restore_focus=True):
        if self.password_editor is None:
            return False
        if self.action_busy:
            return True
        editor, row, button = self.password_editor, self.selected_wifi_row, self.password_editor_button
        self.password_editor = self.selected_wifi_row = self.password_editor_button = None
        editor.destroy()
        if row is not None:
            row.get_style_context().remove_class("selected")
        if restore_focus:
            (button if button is not None else self.manual_button).grab_focus()
        return True


class SavedWifiWindow(SettingsPage):
    """Reusable saved-network manager owned by one WifiChooser."""
    scroll_page = False

    def __init__(self, chooser):
        super().__init__()
        self.chooser = chooser
        self._closed = False
        self.rows = {}
        self.inline_panel = None
        self.inline_trigger = None
        self.set_title("已保存网络")
        self.set_default_size(500, 340)
        self.set_position(Gtk.WindowPosition.CENTER_ON_PARENT)
        self.set_resizable(False)
        self.set_decorated(False)
        self.set_type_hint(Gdk.WindowTypeHint.DIALOG)
        self.set_transient_for(chooser)
        self.set_modal(True)
        self.set_destroy_with_parent(True)
        self.get_style_context().add_class("dialog-window")
        make_rounded_window(self, radius=20, inset=0)
        panel = Gtk.Box(orientation=Gtk.Orientation.VERTICAL, spacing=0)
        panel.get_style_context().add_class("dialog-panel")
        self.pack_start(panel, True, True, 0)
        title = Gtk.Label(label="已保存网络")
        title.set_xalign(0)
        title.get_style_context().add_class("dialog-title")
        panel.pack_start(title, False, False, 0)
        self.list_box = Gtk.Box(orientation=Gtk.Orientation.VERTICAL, spacing=8)
        self.status = Gtk.Label(label="")
        self.status.set_xalign(0)
        self.status.set_line_wrap(True)
        self.status.set_max_width_chars(46)
        self.status.get_style_context().add_class("wifi-status")
        panel.pack_start(self.status, False, False, 0)
        scroll = Gtk.ScrolledWindow()
        scroll.set_policy(Gtk.PolicyType.NEVER, Gtk.PolicyType.AUTOMATIC)
        scroll.set_margin_top(16)
        scroll.get_style_context().add_class("network-scroll")
        scroll.add(self.list_box)
        self.list_box.set_focus_vadjustment(scroll.get_vadjustment())
        panel.pack_start(scroll, True, True, 0)
        footer = Gtk.Box(orientation=Gtk.Orientation.HORIZONTAL, spacing=10)
        footer.set_halign(Gtk.Align.END)
        self.refresh_button = Gtk.Button(label="刷新")
        self.refresh_button.get_style_context().add_class("wifi-action")
        self.refresh_button.connect("clicked", lambda *_: chooser.load_networks(rescan=False))
        footer.pack_start(self.refresh_button, False, False, 0)
        close = Gtk.Button(label="关闭")
        close.get_style_context().add_class("wifi-action")
        close.connect("clicked", lambda *_: self.hide_manager())
        footer.pack_start(close, False, False, 0)
        pack_settings_actions(panel, footer, at_end=True)
        self.connect("delete-event", self.on_delete)
        self.connect("destroy", self.on_destroy)

    def on_delete(self, *_args):
        self.hide_manager()
        return True

    def show_inline(self, row, panel, focus, trigger=None):
        self.dismiss_inline(restore_focus=False)
        self.inline_panel, self.inline_trigger = panel, trigger
        row.get_style_context().add_class('selected')
        self.list_box.pack_start(panel, False, False, 0)
        self.list_box.reorder_child(panel, self.list_box.get_children().index(row) + 1)

        def closed(*_args):
            self.inline_panel = self.inline_trigger = None
            row.get_style_context().remove_class('selected')

        panel.connect('destroy', closed)
        self.chooser.show_inline_panel(panel, panel, row, focus)

    def dismiss_inline(self, restore_focus=True):
        if self.inline_panel is None:
            return False
        trigger = self.inline_trigger
        self.inline_panel.destroy()
        if restore_focus and trigger is not None:
            trigger.grab_focus()
        return True

    def go_back(self):
        editor = self.chooser.password_editor
        if editor is not None and editor.get_parent() is self.list_box:
            self.chooser.dismiss_password_editor()
        elif self.inline_panel is None:
            self.hide_manager()
        elif not self.chooser.action_busy:
            self.dismiss_inline()

    def hide_manager(self):
        if self._closed:
            return
        editor = self.chooser.password_editor
        editing = editor is not None and editor.get_parent() is self.list_box
        if self.chooser.action_busy and (editing or self.inline_panel is not None):
            return
        if editing:
            self.chooser.dismiss_password_editor(restore_focus=False)
        self.dismiss_inline(restore_focus=False)
        self.hide()
        self.set_modal(False)
        if not self.chooser._closed:
            self.chooser.present()

    def on_destroy(self, *_args):
        self._closed = True


class NetworkConfigWindow(SettingsPage):
    """Small DHCP/static editor for one NetworkManager device."""

    def active_window(self):
        window = getattr(self, 'confirm_window', None)
        return window if window is not None and window.get_visible() else self

    def __init__(self, parent, device, wifi_profiles=None, active_profile="", wifi_ip_draft=None):
        super().__init__()
        self.parent_window = parent
        self.device = device
        self.wifi_profiles = None if wifi_profiles is None else {item['uuid']: item for item in wifi_profiles}
        self.wifi_ip_draft = wifi_ip_draft
        self.connection = "" if self._is_wifi() else self._connection_name()
        self.set_title("网络参数设置")
        self.set_default_size(620, 1)
        self.set_position(Gtk.WindowPosition.CENTER_ALWAYS)
        self.set_resizable(False)
        self.set_decorated(False)
        self.set_type_hint(Gdk.WindowTypeHint.DIALOG)
        self.set_transient_for(parent)
        self.set_modal(False)
        self.get_style_context().add_class("dialog-window")
        make_rounded_window(self, radius=20, inset=0)

        panel = Gtk.Box(orientation=Gtk.Orientation.VERTICAL, spacing=0)
        panel.get_style_context().add_class("dialog-panel")
        self.add(panel)
        title = Gtk.Label(label=("无线网络参数" if self._is_wifi() else "有线网络参数"))
        title.set_xalign(0)
        title.get_style_context().add_class("dialog-title")
        panel.pack_start(title, False, False, 0)
        connection_label = self.connection if self.connection not in ("", "--") else "未连接"
        self.subtitle = Gtk.Label(label=("" if self._is_wifi() else "设备：%s    连接：%s" % (device, connection_label)))
        self.subtitle.set_xalign(0)
        self.subtitle.set_margin_top(7)
        self.subtitle.get_style_context().add_class("dialog-text")
        panel.pack_start(self.subtitle, False, False, 0)

        if self.wifi_profiles is not None:
            self.wifi_choice = Gtk.ComboBoxText()
            self.wifi_choice.get_style_context().add_class("network-method")
            self.wifi_choice.set_margin_top(12)
            for profile_uuid, profile in self.wifi_profiles.items():
                label = profile['ssid'] + ("（当前连接）" if profile_uuid == active_profile else "")
                self.wifi_choice.append(profile_uuid, label)
            if not self.wifi_profiles or self.wifi_ip_draft:
                self.wifi_choice.append('draft', '下次连接的新 Wi‑Fi')
            self.wifi_choice.set_active_id(active_profile if active_profile in self.wifi_profiles else next(iter(self.wifi_profiles), 'draft'))
            self.wifi_choice.set_no_show_all(not self.wifi_profiles)
            panel.pack_start(self.wifi_choice, False, False, 0)

        method_box = Gtk.Box(orientation=Gtk.Orientation.HORIZONTAL, spacing=12)
        method_box.set_margin_top(20)
        label = Gtk.Label(label="地址方式")
        label.set_xalign(0)
        label.get_style_context().add_class("form-label")
        method_box.pack_start(label, False, False, 0)
        self.method = Gtk.ComboBoxText()
        self.method.append("auto", "自动获取（DHCP）")
        self.method.append("manual", "手动设置（静态）")
        self.method.set_active_id("auto")
        self.method.get_style_context().add_class("network-method")
        self.method.connect("changed", self._method_changed)
        method_box.pack_start(self.method, True, True, 0)
        panel.pack_start(method_box, False, False, 0)

        self.fields = {}
        self.static_fields = Gtk.Box(orientation=Gtk.Orientation.VERTICAL, spacing=0)
        panel.pack_start(self.static_fields, False, False, 0)
        for key, text in (("address", "IP 地址"), ("prefix", "子网掩码"), ("gateway", "网关"), ("dns", "DNS")):
            row = Gtk.Box(orientation=Gtk.Orientation.HORIZONTAL, spacing=12)
            row.set_margin_top(12)
            lab = Gtk.Label(label=text)
            lab.set_size_request(95, -1)
            lab.set_xalign(0)
            lab.get_style_context().add_class("form-label")
            row.pack_start(lab, False, False, 0)
            entry = Gtk.Entry()
            entry.get_style_context().add_class("form-entry")
            entry.set_placeholder_text("自动获取" if key != "dns" else "例如 223.5.5.5、1.1.1.1")
            row.pack_start(entry, True, True, 0)
            self.fields[key] = entry
            self.static_fields.pack_start(row, False, False, 0)
        self.static_fields.show_all()
        self.static_fields.set_no_show_all(True)
        self.error = Gtk.Label()
        self.error.set_xalign(0)
        self.error.set_margin_top(10)
        self.error.get_style_context().add_class("error-text")
        hide_empty_settings_label(self.error)
        panel.pack_start(self.error, False, False, 0)
        footer = Gtk.Box(orientation=Gtk.Orientation.HORIZONTAL, spacing=10)
        footer.set_halign(Gtk.Align.END)
        cancel = Gtk.Button(label="取消")
        cancel.get_style_context().add_class("secondary-button")
        cancel.connect("clicked", lambda *_: self.destroy())
        save = Gtk.Button(label="保存")
        save.get_style_context().add_class("primary-button")
        save.connect("clicked", self.save)
        footer.pack_start(cancel, False, False, 0)
        footer.pack_start(save, False, False, 0)
        pack_settings_actions(panel, footer, at_end=True)
        self.set_default(save)
        self.connect("delete-event", close_window)
        self.connect("key-press-event", self.on_key_press)
        if self.wifi_profiles is not None:
            self.wifi_choice.connect('changed', self._wifi_profile_changed)
            self._wifi_profile_changed()
        else:
            self._load_values()
            self._method_changed()

    def _is_wifi(self):
        return self.wifi_profiles is not None

    def _connection_name(self):
        return subprocess.run(["nmcli", "-g", "GENERAL.CONNECTION", "device", "show", self.device], capture_output=True, text=True, check=False).stdout.strip()

    def _load_values(self):
        if self.connection not in ("", "--"):
            config = {}
            for key, nm in (("ipv4Method", "ipv4.method"), ("configuredIPv4", "ipv4.addresses"),
                            ("configuredGateway", "ipv4.gateway"), ("configuredDNS", "ipv4.dns")):
                config[key] = subprocess.run(["nmcli", "-g", nm, "connection", "show", self.connection], capture_output=True, text=True, check=False).stdout.strip()
        else:
            try:
                status = terminal_network_request('network?device=' + quote(self.device, safe=''), timeout=5)
                config = next((item for item in status.get('devices', []) if item.get('device') == self.device), {})
            except (OSError, RuntimeError, ValueError):
                self.error.set_text("无法读取已保存的有线配置")
                return
        self._show_values(config)

    def _wifi_profile_changed(self, *_args):
        selected = self.wifi_choice.get_active_id()
        self.error.set_text('')
        config = self.wifi_profiles.get(selected, {})
        if selected == 'draft':
            self.subtitle.set_text('可先保存地址参数，下次连接新的 Wi‑Fi 时应用。')
            if self.wifi_ip_draft:
                draft = self.wifi_ip_draft
                config = {'ipv4Method': 'manual', 'configuredIPv4': '%s/%s' % (draft['address'], draft['prefix']),
                          'configuredGateway': draft.get('gateway', ''), 'configuredDNS': ' '.join(draft.get('dns') or [])}
        else:
            self.subtitle.set_text('选择要配置的 Wi‑Fi 网络。')
        self._show_values(config)

    def _show_values(self, config):
        self.method.set_active_id("manual" if config.get("ipv4Method") == "manual" else "auto")
        address, _, prefix = config.get("configuredIPv4", "").split(",", 1)[0].strip().partition("/")
        self.fields["prefix"].set_text(prefix)
        self.fields["address"].set_text(address)
        self.fields["gateway"].set_text(config.get("configuredGateway", ""))
        self.fields["dns"].set_text(config.get("configuredDNS", "").replace(",", " "))
        self._method_changed()

    def _method_changed(self, *_args):
        active = self.method.get_active_id() == "manual"
        self.static_fields.set_visible(active)
        for entry in self.fields.values():
            entry.set_sensitive(active)
        self.resize(620, 1)

    def save(self, _button):
        self.error.get_style_context().add_class('error-text')
        wifi = self._is_wifi()
        body = {'device': self.device, 'type': 'wifi' if wifi else 'ethernet', 'mode': 'dhcp'}
        if wifi:
            profile = self.wifi_choice.get_active_id()
            if profile == 'draft':
                body['saveOnly'] = True
            else:
                body['profile'] = profile
        if self.method.get_active_id() == "auto":
            body.update(prefix=24, dns=[])
        else:
            address = self.fields["address"].get_text().strip()
            prefix = self.fields["prefix"].get_text().strip() or "24"
            gateway = self.fields["gateway"].get_text().strip()
            dns = self.fields["dns"].get_text().strip().replace(",", " ")
            if not address:
                self.error.set_text("静态模式必须填写 IP 地址")
                return
            try:
                if "." in prefix:
                    prefix = str(ipaddress.ip_network("0.0.0.0/" + prefix).prefixlen)
                if not 0 <= int(prefix) <= 32:
                    raise ValueError
            except ValueError:
                self.error.set_text("子网掩码格式不正确，例如 255.255.255.0 或 24")
                return
            body.update(mode='static', address=address, prefix=int(prefix), gateway=gateway, dns=dns.split())
        self.set_sensitive(False)
        self.error.set_text('正在保存网络参数…')
        def worker():
            try:
                result, error = terminal_network_request('network/apply', body), ''
            except Exception as exc:
                result, error = {}, str(exc)
            GLib.idle_add(self.applied, result, error)
        threading.Thread(target=worker, daemon=True).start()

    def applied(self, result, error):
        if not self.get_visible():
            return False
        if error:
            self.set_sensitive(True)
            self.error.set_text(error)
            return False
        if result.get('saved'):
            if self._is_wifi():
                parent = self.parent_window
                hint = ('下次连接新的 Wi‑Fi 时应用。' if self.wifi_choice.get_active_id() == 'draft'
                        else '下次连接所选网络时生效。')
                self.destroy()
                InfoWindow(parent, 'Wi‑Fi 配置已保存', hint).show_all()
                return False
            self.set_sensitive(True)
            self.error.get_style_context().remove_class('error-text')
            self.error.set_text('有线配置已保存，插上网线后生效。')
            return False
        self.confirm_window = NetworkConfirmationWindow(self, result)
        self.confirm_window.connect('destroy', lambda *_: self.set_sensitive(True) if self.get_visible() else None)
        self.confirm_window.show_all()
        return False

    def on_key_press(self, _widget, event):
        if event.keyval == Gdk.KEY_Escape:
            return close_window(self)
        return False


class NetworkConfirmationWindow(SettingsPage):
    def __init__(self, owner, operation, *, on_done=None, inline=False):
        super().__init__()
        self.owner, self.operation = owner, operation
        self.on_done = on_done
        self._closed, self.busy = False, False
        self.checking = False
        self.verified_message = ''
        self.deadline = time.monotonic() + operation.get('expiresInSeconds', 90)
        panel = Gtk.Box(orientation=Gtk.Orientation.VERTICAL, spacing=8 if inline else 16)
        self.add(panel)
        if not inline:
            self.set_title('确认网络更改'); self.set_default_size(540, 320)
            self.set_transient_for(owner); self.set_destroy_with_parent(True)
            self.set_position(Gtk.WindowPosition.CENTER_ALWAYS); self.set_resizable(False); self.set_decorated(False)
            self.get_style_context().add_class('dialog-window'); make_rounded_window(self, 20, 0)
            panel.get_style_context().add_class('dialog-panel')
        title = Gtk.Label(label='确认网络更改'); title.set_xalign(0); title.get_style_context().add_class('dialog-title')
        panel.pack_start(title, False, False, 0)
        hint = Gtk.Label(label='请确认新网络可用后保存。超时会恢复原配置。' if inline
                         else '请确认新网络可用后保存。关闭此窗口或不确认，将自动恢复原配置。')
        hint.set_xalign(0); hint.set_line_wrap(True); hint.set_max_width_chars(38)
        panel.pack_start(hint, False, False, 0)
        self.status = Gtk.Label(); self.status.set_xalign(0); self.status.set_line_wrap(True)
        panel.pack_start(self.status, False, False, 0)
        footer = Gtk.Box(spacing=10); self.buttons = []
        for label, confirmed in [('恢复原配置', False), ('确认保存', True)]:
            button = Gtk.Button(label=label); button.get_style_context().add_class('primary-button' if confirmed else 'secondary-button')
            button.connect('clicked', lambda _button, choice=confirmed: self.submit(choice))
            footer.pack_start(button, False, False, 0); self.buttons.append(button)
        if not inline:
            close = Gtk.Button(label='返回'); close.connect('clicked', lambda *_: self.destroy()); close.get_style_context().add_class('wifi-action')
            footer.pack_start(close, False, False, 0)
        pack_settings_actions(panel, footer, at_end=True)
        self.connect('destroy', lambda *_: setattr(self, '_closed', True))
        self.connect('delete-event', close_window)
        self.timer = 0
        self.tick(); self.timer = GLib.timeout_add_seconds(1, self.tick)
        self.connect('destroy', lambda *_: GLib.source_remove(self.timer) if self.timer else None)

    def tick(self):
        if self._closed:
            self.timer = 0
            return False
        remaining = max(0, int(self.deadline - time.monotonic() + 0.999))
        if not self.busy:
            applying = bool(self.operation.get('applying'))
            self.buttons[1].set_sensitive(not applying and bool(remaining))
            if applying or not remaining:
                self.status.set_text('正在应用网络配置…' if applying and remaining else '等待终端确认网络恢复…')
                self.check_operation()
            elif getattr(self, 'last_submit_error', ''):
                self.status.set_text(self.last_submit_error)
            else:
                self.status.set_text('剩余 %s 秒，请确认或恢复配置' % remaining)
        return True

    def check_operation(self):
        if self.checking:
            return
        self.checking = True
        def worker():
            try:
                result = terminal_network_request('network/confirm?token=' + quote(self.operation['token'], safe=''), timeout=5)
            except (OSError, RuntimeError, ValueError):
                result = {}
            GLib.idle_add(self.update_operation, result)
        threading.Thread(target=worker, daemon=True).start()

    def update_operation(self, result):
        self.checking = False
        if self._closed or self.busy:
            return False
        if result.get('pending'):
            self.operation['applying'] = result.get('applying', False)
            self.deadline = time.monotonic() + result.get('expiresInSeconds', 0)
            if result.get('operationStatus') == 'recovering':
                self.wait_for_recovery(result)
        elif result.get('result'):
            self.report_recovery(result)
        elif result.get('pending') is False:
            self.report_recovery({'result': 'unknown', 'message': '无法获取操作结果，请查看当前网络状态。'})
        return False

    def report_recovery(self, result):
        if self._closed:
            return False
        self.verified_message = result.get('message', '') or '网络接入已恢复。'
        if self.on_done is not None:
            self.on_done(result.get('result') == 'connected')
        else:
            self.busy = True
            for button in self.buttons:
                button.set_sensitive(False)
            self.status.set_text(self.verified_message)
        return False

    def wait_for_recovery(self, operation):
        if self._closed:
            return False
        self.busy = True
        for button in self.buttons:
            button.set_sensitive(False)
        self.status.set_text('正在恢复网络接入…')
        def worker():
            try:
                result = wait_for_wifi_operation(operation, lambda: self._closed) or {}
            except (OSError, RuntimeError, ValueError) as error:
                result = {'result': 'recovery_failed', 'message': str(error)}
            GLib.idle_add(self.report_recovery, result)
        threading.Thread(target=worker, daemon=True).start()
        return False

    def submit(self, confirmed):
        if self.busy:
            return
        self.busy = True
        self.last_submit_error = ''
        for button in self.buttons:
            button.set_sensitive(False)
        def worker():
            try:
                result = terminal_network_request('network/confirm', {'token': self.operation['token'], 'confirmed': confirmed})
                if result.get('pending'):
                    GLib.idle_add(self.wait_for_recovery, result)
                    return
                error = ''
            except Exception as exc:
                error = str(exc)
            GLib.idle_add(self.finished, error, confirmed)
        threading.Thread(target=worker, daemon=True).start()

    def finished(self, error, confirmed=True):
        if self._closed:
            return False
        self.busy = False
        if error:
            self.last_submit_error = error
            if self.on_done is not None and time.monotonic() >= self.deadline:
                self.on_done(None)
                return False
            self.status.set_text(error)
            for button in self.buttons:
                button.set_sensitive(time.monotonic() < self.deadline)
        elif self.on_done is not None:
            self.verified_message = '已恢复原网络配置。' if not confirmed else ''
            self.on_done(confirmed)
        else:
            self.owner.destroy()
        return False


def terminal_network_request(endpoint, body=None, *, timeout=65):
    """Use the same local API/rollback policy as the web settings."""
    data = None if body is None else json.dumps(body).encode('utf-8')
    request = Request('http://127.0.0.1/api/v1/terminal/' + endpoint, data=data,
                      headers={'Content-Type': 'application/json', 'Origin': 'http://127.0.0.1'})
    try:
        with urlopen(request, timeout=timeout) as response:
            return json.load(response)
    except HTTPError as error:
        raise RuntimeError(error.read(1024).decode('utf-8', errors='replace').strip() or '网络操作失败') from None


def validate_settings_address(kind, value):
    try:
        result = terminal_network_request('address/validate', {'kind': kind, 'url': value}, timeout=3)
    except (OSError, ValueError):
        raise RuntimeError('暂时无法连接终端服务校验地址，请稍后重试。') from None
    if not isinstance(result, dict) or not isinstance(result.get('url'), str):
        raise RuntimeError('终端服务未返回有效的地址校验结果。')
    return result['url']


class HotspotWindow(SettingsPage):
    def __init__(self, parent):
        super().__init__()
        self._closed = False
        self.value = {}
        self.busy = False
        self._reading = False
        self._read_generation = 0
        self.set_title('维护热点')
        self.set_default_size(560, 350)
        self.set_position(Gtk.WindowPosition.CENTER_ON_PARENT)
        self.set_resizable(False)
        self.set_decorated(False)
        self.set_transient_for(parent)
        self.set_destroy_with_parent(True)
        self.get_style_context().add_class('dialog-window')
        make_rounded_window(self, radius=20, inset=0)
        panel = Gtk.Box(orientation=Gtk.Orientation.VERTICAL, spacing=14)
        panel.get_style_context().add_class('dialog-panel')
        self.add(panel)
        title = Gtk.Label(label='维护热点'); title.set_xalign(0)
        title.get_style_context().add_class('dialog-title'); panel.pack_start(title, False, False, 0)
        hint = Gtk.Label(label='用于手机临时连接配置。开启热点会替换同一网卡的 Wi-Fi 连接。')
        hint.set_line_wrap(True); hint.set_max_width_chars(42); hint.set_xalign(0)
        hint.get_style_context().add_class('hint'); panel.pack_start(hint, False, False, 0)
        self.status = Gtk.Label(label='正在读取…'); self.status.set_xalign(0); self.status.set_line_wrap(True)
        panel.pack_start(self.status, False, False, 0)
        self.notice = Gtk.Label(xalign=0, wrap=True, no_show_all=True)
        self.notice.get_style_context().add_class('hint')
        panel.pack_start(self.notice, False, False, 0)
        self.action_status = Gtk.Label(xalign=0, wrap=True, no_show_all=True)
        panel.pack_start(self.action_status, False, False, 0)
        self.credentials = Gtk.Label(); self.credentials.set_xalign(0); self.credentials.set_selectable(True)
        self.credentials.set_no_show_all(True); panel.pack_start(self.credentials, False, False, 0)
        actions = Gtk.Box(spacing=8)
        self.buttons = {}
        for action, label in [('start', '开启热点'), ('stop', '关闭热点'), ('credentials', '显示热点凭据')]:
            button = Gtk.Button(label=label); button.get_style_context().add_class('wifi-action')
            button.connect('clicked', lambda _button, task=action: self.request(task))
            button.set_sensitive(False)
            self.buttons[action] = button; actions.pack_start(button, False, False, 0)
        pack_settings_actions(panel, actions)
        footer = Gtk.Box(spacing=10); footer.set_halign(Gtk.Align.END)
        refresh = Gtk.Button(label='刷新'); refresh.connect('clicked', lambda *_: self.request())
        refresh.get_style_context().add_class('secondary-button'); footer.pack_start(refresh, False, False, 0)
        close = Gtk.Button(label='返回'); close.connect('clicked', lambda *_: self.destroy())
        close.get_style_context().add_class('primary-button'); footer.pack_start(close, False, False, 0)
        pack_settings_actions(panel, footer, at_end=True)
        self.connect('destroy', self.stop_status_polling)
        self.connect('delete-event', close_window)
        self.connect('key-press-event', lambda _widget, event: close_window(self) if event.keyval == Gdk.KEY_Escape else False)
        GLib.idle_add(self.request)
        self._poll_source = GLib.timeout_add_seconds(2, self.poll_status)

    def stop_status_polling(self, *_args):
        self._closed = True
        GLib.source_remove(self._poll_source)

    def poll_status(self):
        if self.get_visible():
            self.request()
        return True

    def read_status(self):
        if self._reading:
            return
        self._reading = True
        generation = self._read_generation

        def worker():
            try:
                value = terminal_network_request('network/hotspot', timeout=8)
            except (OSError, RuntimeError, ValueError) as error:
                value = {'error': str(error)}
            GLib.idle_add(self.status_read, generation, value)

        threading.Thread(target=worker, daemon=True).start()

    def status_read(self, generation, value):
        self._reading = False
        if not self._closed and generation == self._read_generation:
            self.render_status(value)
        return False

    def show_action_status(self, text):
        self.action_status.set_text(text)
        self.action_status.set_visible(bool(text))

    def request(self, action=None, confirmed=False):
        if self._closed:
            return False
        if action is None:
            self.read_status()
            return False
        if self.busy:
            return False
        devices = [item for item in self.value.get('interfaces', []) if item.get('ap') and
                   item.get('state') not in ('unmanaged', 'unavailable')]
        free = [item for item in devices if not (item.get('state') or '').startswith(('connected', 'connecting'))]
        if action == 'start' and devices and not free and not confirmed:
            page = InfoWindow(self, '确认切换到维护热点',
                              '当前无线网卡用于 Wi-Fi。继续将断开 Wi-Fi，切换失败时终端会尝试恢复可用的接入。')
            button = Gtk.Button(label='切换到热点')
            def accepted(*_args):
                page.destroy()
                self.request(action, confirmed=True)
            button.connect('clicked', accepted)
            page.get_children()[0].pack_end(button, False, False, 0)
            page.show_all()
            return False
        self.busy = True
        self._read_generation += 1
        self.credentials.hide()
        for button in self.buttons.values():
            button.set_sensitive(False)
        self.show_action_status({'start': '正在请求开启热点…', 'stop': '正在请求关闭热点…',
                                 'credentials': '正在读取热点凭据…'}[action])
        interface = self.value.get('interface') or next((item['name'] for item in free or devices), '')
        body = {'action': action, 'interface': interface, 'confirmDisruption': confirmed}
        def worker():
            try:
                value = terminal_network_request('network/hotspot', body, timeout=110 if action in ('start', 'stop') else 15)
                error = ''
            except (OSError, RuntimeError, ValueError) as exc:
                value, error = {}, str(exc)
            GLib.idle_add(self.finished, action, value, error)
        threading.Thread(target=worker, daemon=True).start()
        return False

    def finished(self, action, value, error):
        if self._closed:
            return False
        if action:
            self.busy = False
            self._read_generation += 1
        self.render_status(value)
        if error:
            self.show_action_status(error)
            if action:
                self.read_status()
        elif action == 'credentials' and value.get('active') and value.get('password'):
            self.credentials.set_text('热点：%s\n密码：%s' % (value.get('ssid', ''), value['password']))
            self.credentials.show()
            self.show_action_status('')
        elif action == 'stop' and value.get('active') is False and not value.get('broadcasting') and not value.get('changing'):
            self.show_action_status('热点已关闭，终端会尝试自动连接已保存的 Wi-Fi。')
        elif action:
            self.show_action_status('' if action == 'start' and value.get('active') and not value.get('changing') else
                                    '操作请求已返回，当前结果暂未确认。')
        return False

    def render_status(self, value):
        self.value = {key: item for key, item in value.items() if key != 'password'}
        active, supported = bool(value.get('active')), bool(value.get('supported'))
        broadcasting = value.get('broadcasting', active)
        changing = bool(value.get('changing'))
        known = not changing and isinstance(value.get('supported'), bool)
        if not known:
            status = '当前热点状态暂未确认'
        elif not supported:
            status = '此设备不支持维护热点'
        else:
            hotspot_status = '已开启' if active else '热点已开启，接入恢复中' if broadcasting else '已关闭'
            status = ' · '.join(filter(None, (hotspot_status, value.get('interface'), value.get('ssid'))))
        self.status.set_text(status)
        notice = '网络正在切换，等待终端确认。' if changing else value.get('error', '')
        self.notice.set_text(notice)
        self.notice.set_visible(bool(notice))
        available = known and supported and not self.busy
        self.buttons['start'].set_sensitive(available and not broadcasting)
        self.buttons['stop'].set_sensitive(available and broadcasting)
        self.buttons['credentials'].set_sensitive(available and active)
        if not known or not active:
            self.credentials.set_text('')
            self.credentials.hide()


class NetworkMenu(SettingsPage):
    def __init__(self, parent=None):
        super().__init__()
        self.wifi_window = self.config_window = self.server_window = self.info_window = self.hotspot_window = self.web_window = None
        self.set_title("网络设置")
        self.set_default_size(760, 560)
        self.set_position(Gtk.WindowPosition.CENTER)
        self.set_resizable(False)
        self.set_decorated(False)
        self.set_type_hint(Gdk.WindowTypeHint.DIALOG)
        if parent is not None:
            self.set_transient_for(parent)
            self.set_modal(False)
        self.get_style_context().add_class("settings-window")
        make_rounded_window(self, radius=26, inset=0)
        panel = Gtk.Box(orientation=Gtk.Orientation.VERTICAL, spacing=18)
        panel.get_style_context().add_class("panel")
        self.add(panel)
        title = Gtk.Label(label="网络设置")
        title.set_xalign(0)
        title.get_style_context().add_class("dialog-title")
        panel.pack_start(title, False, False, 0)
        subtitle = Gtk.Label(label="选择要进行的网络操作")
        subtitle.set_xalign(0)
        subtitle.get_style_context().add_class("hint")
        panel.pack_start(subtitle, False, False, 0)
        grid = Gtk.Grid(column_spacing=12, row_spacing=12)
        grid.set_column_homogeneous(True)
        panel.pack_start(grid, False, False, 0)
        self._status_timer = None
        self._status_pills = {}
        options = [
            ("status", "↕", "当前网络状态", "查看活动网卡、IP、网关和 DNS", lambda: self.show_child("info_window", lambda: NetworkStatusWindow(self)), "violet"),
            ("wifi", "◎", "连接 Wi‑Fi", "连接无线网络和设置无线参数", self.open_wifi, "green"),
            ("ethernet", "⚙", "有线网络参数", "设置 DHCP、IP、网关和 DNS", self.open_wired_config, ""),
            ("hotspot", "◉", "维护热点", "查看热点状态、开关和连接凭据", lambda: self.show_child('hotspot_window', lambda: HotspotWindow(self)), "amber"),
        ]
        for i, (icon_name, glyph_text, name, text, callback, color) in enumerate(options):
            button = Gtk.Button()
            button.set_hexpand(True)
            button.get_style_context().add_class("option-card")
            content = Gtk.Box(orientation=Gtk.Orientation.HORIZONTAL, spacing=10)
            content.set_valign(Gtk.Align.CENTER)
            content.get_style_context().add_class("option-content")
            badge = Gtk.Box(orientation=Gtk.Orientation.VERTICAL)
            badge.set_halign(Gtk.Align.CENTER)
            badge.set_valign(Gtk.Align.CENTER)
            badge.get_style_context().add_class("icon-badge")
            if color:
                badge.get_style_context().add_class(color)
            icon = make_icon_widget(icon_name, ICON_COLOR_HEX.get(color, '#0066cc'), glyph_text, size=20, color_class=color)
            badge.pack_start(icon, True, True, 0)
            content.pack_start(badge, False, False, 0)
            text_box = Gtk.Box(orientation=Gtk.Orientation.VERTICAL, spacing=4)
            text_box.set_valign(Gtk.Align.CENTER)
            heading = Gtk.Label(label=name)
            heading.set_xalign(0)
            heading.get_style_context().add_class("option-title")
            detail = Gtk.Label(label=text)
            detail.set_xalign(0)
            detail.set_line_wrap(True)
            detail.set_max_width_chars(16)
            detail.get_style_context().add_class("option-text")
            pill = Gtk.Label()
            pill.set_xalign(0)
            pill.set_halign(Gtk.Align.START)
            pill.set_no_show_all(True)
            pill.get_style_context().add_class("card-status-pill")
            text_box.pack_start(heading, False, False, 0)
            text_box.pack_start(detail, False, False, 0)
            text_box.pack_start(pill, False, False, 0)
            self._status_pills[icon_name] = pill
            content.pack_start(text_box, True, True, 0)
            button.add(content)
            button.connect("clicked", lambda _b, fn=callback: fn())
            grid.attach(button, i % 2, i // 2, 1, 1)
        self.connect("key-press-event", self.on_key_press)
        self.connect("delete-event", close_window)
        self.connect("destroy", self.destroy_children)
        self._status_timer = GLib.timeout_add(140, self._schedule_card_status)

    def _cancel_status_timer(self):
        if self._status_timer is not None:
            try:
                GLib.source_remove(self._status_timer)
            except Exception:
                pass
            self._status_timer = None

    def _set_pill(self, key, label, tone):
        pill = self._status_pills.get(key)
        if pill is None or self._page_destroyed:
            return
        ctx = pill.get_style_context()
        for cls in ('ok', 'warn', 'neutral'):
            ctx.remove_class(cls)
        ctx.add_class(tone)
        pill.set_text(label)
        pill.show()

    def _schedule_card_status(self):
        self._status_timer = None
        if self._page_destroyed:
            return False

        def worker():
            results = []
            try:
                interfaces, _ = collect_network_status()
                count = len(interfaces)
                if count > 0:
                    results.append(('status', '%d 个活动网卡' % count, 'ok'))
                else:
                    results.append(('status', '未连网', 'neutral'))
                has_wifi = any(info.get('role') == '已连接 Wi‑Fi' for info in interfaces.values())
                results.append(('wifi', '已连接' if has_wifi else '未连接', 'ok' if has_wifi else 'neutral'))
            except Exception:
                pass
            try:
                hs = terminal_network_request('network/hotspot', timeout=3)
                if isinstance(hs, dict) and not hs.get('changing') and isinstance(hs.get('supported'), bool):
                    if not hs['supported']:
                        results.append(('hotspot', '不支持', 'neutral'))
                    elif hs.get('active'):
                        results.append(('hotspot', '已开启', 'warn'))
                    elif hs.get('broadcasting'):
                        results.append(('hotspot', '恢复中', 'warn'))
                    else:
                        results.append(('hotspot', '已关闭', 'neutral'))
            except Exception:
                pass
            if results and not self._page_destroyed:
                GLib.idle_add(self._apply_card_status, results)

        threading.Thread(target=worker, daemon=True).start()
        return False

    def _apply_card_status(self, results):
        if self._page_destroyed:
            return False
        for key, label, tone in results:
            self._set_pill(key, label, tone)
        return False

    def destroy_children(self, *_args):
        self._cancel_status_timer()
        for child in (self.wifi_window, self.config_window, self.server_window, self.info_window, self.hotspot_window, self.web_window):
            if child is not None:
                child.destroy()

    def active_window(self):
        for child in (self.wifi_window, self.config_window, self.server_window, self.info_window, self.hotspot_window, self.web_window):
            if child is not None and child.get_visible():
                return child.active_window() if hasattr(child, 'active_window') else child
        return self

    def show_child(self, name, factory):
        child = getattr(self, name)
        if child is not None and child.get_visible():
            present_window(child)
            return child
        self.set_sensitive(False)
        child = factory()
        setattr(self, name, child)
        def child_closed(*_args):
            setattr(self, name, None)
            if self.get_visible():
                self.set_sensitive(True)
                present_window(self)
        child.connect("destroy", child_closed)
        child.show_all()
        present_window(child)
        return child

    def on_key_press(self, _widget, event):
        if event.keyval == Gdk.KEY_Escape:
            return close_window(self)
        return False

    def open_wifi(self):
        # Keep the network menu present but temporarily disabled underneath
        # the chooser. Hiding a modal parent can leave the child unmapped on
        # lightweight Openbox sessions; sensitivity preserves a reliable
        # transient relationship and still prevents double clicks.
        self.show_child("wifi_window", lambda: WifiChooser(self))

    def wifi_finished(self, *_args):
        self.set_sensitive(True)
        self.present()

    def _open_config(self, device):
        if not device:
            self.show_child("info_window", lambda: InfoWindow(self, "没有可用网卡", "未检测到对应的活动网卡。", error=True))
            return
        self.show_child("config_window", lambda: NetworkConfigWindow(self, device))

    def open_wired_config(self):
        result = subprocess.run(["nmcli", "-t", "-f", "DEVICE,TYPE", "device", "status"], capture_output=True, text=True, check=False)
        device = next((line.split(":", 1)[0] for line in result.stdout.splitlines() if ":ethernet" in line), "")
        self._open_config(device)

    def open_server_config(self):
        self.show_child("server_window", lambda: ServerConfigWindow(self))


class ServerConfigWindow(SettingsPage):
    """Configure the central server URL without requiring a local backend."""
    focus_navigation_on_show = True
    CONFIG_DIR = "/home/screen/.config/canteen-agent"
    CONFIG_FILE = CONFIG_DIR + "/server-url"
    AGENT_CONFIG_FILE = "/etc/canteen-agent/config.json"
    STATE_DIR = "/var/lib/canteen-agent"

    def __init__(self, parent=None):
        super().__init__()
        self.set_title("运维服务端设置")
        # Keep the dialog compact; the status line is a single row and should
        # not leave a large empty panel beneath it.
        self.set_default_size(650, 330)
        self.set_position(Gtk.WindowPosition.CENTER)
        self.set_resizable(False)
        self.set_decorated(False)
        self.set_type_hint(Gdk.WindowTypeHint.DIALOG)
        if parent is not None:
            self.set_transient_for(parent)
        self.get_style_context().add_class("dialog-window")
        make_rounded_window(self, radius=20, inset=0)

        panel = Gtk.Box(orientation=Gtk.Orientation.VERTICAL, spacing=0)
        panel.get_style_context().add_class("dialog-panel")
        self.add(panel)
        title = Gtk.Label(label="运维服务端设置")
        title.set_xalign(0); title.get_style_context().add_class("dialog-title")
        panel.pack_start(title, False, False, 0)
        detail = Gtk.Label(label="终端将主动连接服务端。留空保存会断开平台连接。")
        detail.set_xalign(0); detail.set_margin_top(6); detail.get_style_context().add_class("dialog-text")
        panel.pack_start(detail, False, False, 0)
        label = Gtk.Label(label="服务端地址")
        label.set_xalign(0); label.set_margin_top(22); label.get_style_context().add_class("form-label")
        panel.pack_start(label, False, False, 0)
        self.entry = Gtk.Entry(); self.entry.get_style_context().add_class("form-entry")
        self.entry.set_placeholder_text("例如：https://ops.example.edu.cn")
        self.entry.set_margin_top(7)
        self.entry.set_text(self.saved_address() or '')
        self.entry.set_position(-1)
        panel.pack_start(self.entry, False, False, 0)
        self.status = Gtk.Label(); self.status.set_xalign(0); self.status.set_line_wrap(False); self.status.set_use_markup(True); self.status.set_margin_top(15)
        self.status.get_style_context().add_class("network-note"); panel.pack_start(self.status, False, False, 0)
        self.action_status = Gtk.Label(xalign=0, wrap=True, no_show_all=True)
        self.action_status.set_margin_top(6)
        panel.pack_start(self.action_status, False, False, 0)
        self.refresh_status()
        footer = Gtk.Box(orientation=Gtk.Orientation.HORIZONTAL, spacing=10); footer.set_halign(Gtk.Align.END)
        cancel = Gtk.Button(label="返回"); cancel.get_style_context().add_class("secondary-button"); cancel.connect("clicked", lambda *_: self.destroy())
        save = Gtk.Button(label="保存"); save.get_style_context().add_class("primary-button"); save.connect("clicked", self.save)
        footer.pack_end(save, False, False, 0); footer.pack_end(cancel, False, False, 0); pack_settings_actions(panel, footer, at_end=True)
        self.connect("key-press-event", self.on_key_press); self.connect("delete-event", close_window)
        self._save_started = None
        self._restart = None
        self._restart_error = ""
        self._status_timer = GLib.timeout_add(1200, self.check_save_result)
        self.connect("destroy", self.stop_status_timer)

    def saved_address(self):
        try:
            with open(self.CONFIG_FILE, encoding="utf-8") as config:
                return config.read().strip()
        except FileNotFoundError:
            try:
                with open(self.AGENT_CONFIG_FILE, encoding="utf-8") as config:
                    return str(json.load(config).get("server", {}).get("url") or "").strip()
            except FileNotFoundError:
                return ""
            except (OSError, ValueError, AttributeError):
                return None
        except OSError:
            return None

    def show_action_status(self, message):
        self.action_status.set_text(message)
        self.action_status.set_visible(bool(message))

    def connection_state(self):
        # The Agent refreshes connected only when the server acknowledges it.
        try:
            confirmed_at = os.stat(os.path.join(self.STATE_DIR, "connected")).st_mtime
            active = 0 <= time.time() - confirmed_at < 65
            if os.path.exists(self.CONFIG_FILE):
                active = active and confirmed_at >= os.stat(self.CONFIG_FILE).st_mtime
            if getattr(self, "_save_started", None) is not None:
                active = active and confirmed_at >= self._save_started
        except OSError:
            active = False
        return active, active and os.path.exists(os.path.join(self.STATE_DIR, "bound"))

    def stop_status_timer(self, *_):
        if self._status_timer is not None:
            GLib.source_remove(self._status_timer)
            self._status_timer = None

    def refresh_status(self):
        active, bound = self.connection_state()
        if not active:
            address = self.saved_address()
            if address is None:
                text = "连接状态暂不可用"
            elif not address:
                text = "服务端地址未配置"
            else:
                text = '连接状态：<span foreground="#d64545">未连接</span>　绑定状态：暂无法确认'
        else:
            text = "连接状态：已连接　绑定状态：" + ("已绑定" if bound else "<span foreground=\"#d64545\">未绑定</span>")
        self.status.set_markup(text)
        return active, bound

    def check_save_result(self):
        active, bound = self.refresh_status()
        if self._restart is not None:
            status = self._restart.poll()
            if status is None:
                return True
            self._restart = None
            if status != 0:
                self._restart_error = "地址已保存，但 Agent 重启失败"
        if self._restart_error:
            self.show_action_status(self._restart_error)
            return True
        if self._save_started is not None and active and bound:
            self._status_timer = None
            self.destroy()
            return False
        return True

    def save(self, _button):
        try:
            value = validate_settings_address('server', self.entry.get_text())
        except RuntimeError as error:
            self.show_action_status(str(error))
            return
        try:
            os.makedirs(self.CONFIG_DIR, mode=0o700, exist_ok=True)
            temporary = self.CONFIG_FILE + ".tmp"
            with open(temporary, "w", encoding="utf-8") as f:
                f.write(value + "\n")
            os.chmod(temporary, 0o600)
            os.replace(temporary, self.CONFIG_FILE)
        except OSError as exc:
            self.show_action_status("保存失败：" + str(exc)); return
        # Do not block the GTK main loop while systemd restarts the agent;
        # systemctl may wait on a slow network teardown.
        self.entry.set_text(value)
        self.entry.set_position(-1)
        self._save_started = time.time() if value else None
        self._restart_error = ""
        try:
            self._restart = subprocess.Popen(["systemctl", "--no-block", "restart", "canteen-agent.service"],
                                             stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL,
                                             start_new_session=True)
        except OSError:
            self._restart_error = "地址已保存，但无法启动 Agent 重启请求"
            self.show_action_status(self._restart_error)
            return
        self.show_action_status("服务端地址已保存，已请求重新连接。" if value else
                                "服务端地址已清空，已请求重启 Agent。")

    def on_key_press(self, _widget, event):
        if event.keyval == Gdk.KEY_Escape: return close_window(self)
        return False


class SettingsApplication(Gtk.Application):
    """One settings process per user session and X display."""
    def __init__(self):
        display = os.environ.get("DISPLAY", "default")
        suffix = hashlib.sha256(display.encode()).hexdigest()[:12]
        super().__init__(application_id="com.remoteops.screen.settings.d" + suffix,
                         flags=Gio.ApplicationFlags.HANDLES_COMMAND_LINE)
        self.window = None
        self.restart_browser = False
        self.cache_request_id = ""
        self.cache_result_id = ""

    def do_startup(self):
        """Install the kiosk stylesheet before any application window exists."""
        Gtk.Application.do_startup(self)
        apply_css()

    def request_browser_restart(self):
        self.restart_browser = True

    def request_cache_clear(self, request_id):
        self.cache_request_id = request_id

    def do_command_line(self, command_line):
        args = command_line.get_arguments()[1:]
        mode = args[0] if args and args[0] in ("network", "url") else "settings"
        for index, argument in enumerate(args):
            if argument == "--cache-result" and index + 1 < len(args):
                self.cache_result_id = args[index + 1]
        self.open(mode)
        if self.cache_result_id and self.window is not None:
            self.window.activate(None, 'maintenance')
            BrowserMaintenancePage(self.window.active_page()).show_all()
        self.activate()
        return 0

    def do_activate(self):
        self.open("settings")

    def open(self, mode):
        if self.window is None:
            self.window = Settings()
            def root_closed(*_args):
                self.window = None
                _INPUT_SHIELD.close()
            self.window.connect("destroy", root_closed)
            self.add_window(self.window)
            self.window.show_all()
            if mode != "settings":
                self.window.activate(None, mode)
            present_window(self.window.active_window())
            return
        active = self.window.active_window()
        if active is not self.window:
            present_window(active)
        elif mode != "settings":
            self.window.activate(None, mode)
        else:
            present_window(self.window)


def run():
    app = SettingsApplication()
    status = app.run(sys.argv)
    if app.restart_browser:
        # The launcher waits for this GTK process to exit before it restarts
        # Chromium.  A remote Gtk.Application activation has its own app
        # object and therefore cannot produce this status by itself.
        return 75
    if getattr(app, "cache_request_id", ""):
        print(app.cache_request_id, flush=True)
        return 76
    return status


if __name__ == "__main__":
    sys.exit(run())
