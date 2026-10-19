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
from urllib.parse import urlsplit, urlunsplit

import gi

gi.require_version("Gtk", "3.0")
gi.require_version("Gdk", "3.0")
gi.require_version("GdkX11", "3.0")
from gi.repository import Gdk, GdkX11, Gio, GLib, Gtk


CSS = b"""
* {
  font-family: "Noto Sans CJK SC", "Noto Sans", sans-serif;
}
window, window.settings-window, window.dialog-window {
  /* The X11 Shape mask below removes the outside pixels. Keep the GTK
     drawable opaque so anti-aliased CSS corners blend with the panel instead
     of the black root background on an uncomposited Openbox session. */
  background-color: #ffffff;
  background-image: none;
}
.panel {
  background-color: #f6f8fb;
  border: 1px solid #e2e8f0;
  border-radius: 26px;
  padding: 30px 34px 24px;
}
.eyebrow {
  color: #66809e;
  font-size: 12px;
  font-weight: 700;
}
.title {
  color: #182334;
  font-size: 28px;
  font-weight: 700;
}
.subtitle {
  color: #6b7788;
  font-size: 14px;
}
.card {
  min-height: 112px;
  padding: 0;
  border: 1px solid #e0e7f0;
  border-radius: 18px;
  background-image: none;
  background-color: #ffffff;
  color: #182334;
}
.card:hover {
  border-color: #a8c7f2;
  background-color: #f9fbff;
}
.card:active {
  background-color: #f0f6ff;
}
.card-content {
  padding: 19px 20px;
}
.card-title {
  color: #1d2a3b;
  font-size: 17px;
  font-weight: 600;
}
.card-text {
  color: #748195;
  font-size: 13px;
}
.icon-badge {
  min-width: 46px;
  min-height: 46px;
  border-radius: 23px;
  background-color: #e9f2ff;
}
.glyph {
  color: #2e6fce;
  font-size: 23px;
  font-weight: 600;
}
.icon-badge.green { background-color: #e8f7f1; }
.glyph.green { color: #258b68; }
.icon-badge.amber { background-color: #fff4df; }
.glyph.amber { color: #ba7711; }
.icon-badge.violet { background-color: #f0ebff; }
.glyph.violet { color: #7359c7; }
.footer {
  border-top: 1px solid #e4e9f0;
  padding-top: 18px;
}
.hint {
  color: #8a96a6;
  font-size: 12px;
}
.close-button, .secondary-button {
  min-width: 106px;
  min-height: 40px;
  padding: 7px 20px;
  border: 1px solid #d5dde8;
  border-radius: 12px;
  background-image: none;
  background-color: #ffffff;
  color: #536174;
  font-size: 14px;
  font-weight: 600;
}
.close-button:hover, .close-button:focus,
.secondary-button:hover, .secondary-button:focus {
  border-color: #b9c7d9;
  background-color: #f5f8fc;
}
.dialog-panel {
  background-color: #ffffff;
  border: 1px solid #e0e7f0;
  border-radius: 20px;
  padding: 26px;
}
.dialog-title {
  color: #1d2a3b;
  font-size: 20px;
  font-weight: 700;
}
.dialog-text {
  color: #637186;
  font-size: 14px;
}
.dialog-ok, .primary-button {
  min-width: 94px;
  min-height: 38px;
  padding: 7px 18px;
  border: 0;
  border-radius: 10px;
  background-image: none;
  background-color: #2e6fce;
  color: #ffffff;
  font-size: 14px;
  font-weight: 600;
}
.dialog-ok:hover, .dialog-ok:focus,
.primary-button:hover, .primary-button:focus {
  background-color: #245eaf;
}
/* GTK draws an extra native focus ring around clicked buttons.  The panels
 * already provide their own borders and active/hover feedback, so suppress
 * only that ring while keeping the :active visual response intact. */
.card:focus,
.option-card:focus,
.close-button:focus,
.secondary-button:focus,
.dialog-ok:focus,
.primary-button:focus {
  outline: none;
  outline-width: 0;
  box-shadow: none;
}
.network-scroll {
  background-color: transparent;
  border: 0;
}
.network-card {
  padding: 14px 16px;
  border: 1px solid #e0e7f0;
  border-radius: 14px;
  background-color: #f8fafc;
}
.network-name {
  color: #26364b;
  font-size: 15px;
  font-weight: 700;
}
.network-meta {
  color: #8a96a6;
  font-size: 12px;
}
.network-key {
  color: #748195;
  font-size: 13px;
}
.network-value {
  color: #26364b;
  font-size: 13px;
}
.network-note {
  color: #8a96a6;
  font-size: 12px;
}
.network-empty {
  color: #637186;
  font-size: 14px;
  padding: 24px 8px;
}
.form-label {
  color: #26364b;
  font-size: 14px;
  font-weight: 600;
}
.form-entry {
  min-height: 40px;
  padding: 7px 12px;
  border: 1px solid #ced8e5;
  border-radius: 10px;
  background-color: #ffffff;
  color: #1d2a3b;
  caret-color: #2e6fce;
}
.form-entry:focus {
  border-color: #78a8e8;
}
.network-method {
  min-height: 40px;
  background-image: none;
  background-color: transparent;
  border: 0;
}
.network-method button {
  min-height: 40px;
  border: 1px solid #ced8e5;
  border-radius: 10px;
  background-image: none;
  background-color: #ffffff;
  color: #26364b;
}
.network-method button box {
  border: 0;
  background: transparent;
}
.network-method button:hover,
.network-method button:focus {
  background-color: #f5f8fc;
  border-color: #78a8e8;
}
.network-method arrow {
  color: #748195;
}
menu,
menu menuitem {
  border-radius: 10px;
}
menu {
  padding: 5px;
  background-color: #ffffff;
  border: 1px solid #dbe3ed;
}
menu menuitem {
  min-height: 34px;
  padding: 5px 10px;
}
menu menuitem:hover {
  background-color: #f0f6ff;
}
menu menuitem:selected,
menu menuitem:hover,
menu menuitem label,
combobox cellview:selected {
  color: #26364b;
}
.error-text {
  color: #c23d4b;
  font-size: 13px;
}
.option-card, .network-row {
  min-height: 78px;
  padding: 0;
  border: 1px solid #e0e7f0;
  border-radius: 15px;
  background-image: none;
  background-color: #ffffff;
  color: #1d2a3b;
}
.option-card:hover, .network-row:hover {
  border-color: #a8c7f2;
  background-color: #f9fbff;
}
.option-content {
  padding: 15px 17px;
}
.option-title {
  color: #26364b;
  font-size: 15px;
  font-weight: 600;
}
.option-text {
  color: #748195;
  font-size: 12px;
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
                self.display, root, 0, 0, screen.get_width(), screen.get_height(),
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
            width, height = allocation.width, allocation.height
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


class InfoWindow(Gtk.Window):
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
        ok = Gtk.Button(label="知道了")
        ok.set_halign(Gtk.Align.END)
        ok.set_margin_top(18)
        ok.get_style_context().add_class("secondary-button" if error else "dialog-ok")
        ok.connect("clicked", lambda *_: self.destroy())
        panel.pack_end(ok, False, False, 0)
        self.connect("key-press-event", self.on_key_press)
        self.connect("delete-event", close_window)

    def on_key_press(self, _widget, event):
        if event.keyval == Gdk.KEY_Escape:
            return close_window(self)
        return False


def _command_text(args):
    try:
        result = subprocess.run(args, capture_output=True, text=True, check=False)
    except OSError:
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
    for line in _command_text(["ip", "-o", "-4", "addr", "show", "scope", "global"]).splitlines():
        match = address_re.match(line)
        if not match:
            continue
        device, address, prefix = match.groups()
        device = device.split("@", 1)[0]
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
        if not device:
            continue
        info = ensure(device.split("@", 1)[0])
        if gateway and gateway not in info["gateways"]:
            info["gateways"].append(gateway)

    # NetworkManager exposes the DNS servers attached to each connection.
    # Keep DNS per interface where possible; this matters on multi-NIC hosts.
    for device, info in interfaces.items():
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


class NetworkStatusWindow(Gtk.Window):
    def __init__(self, parent):
        super().__init__()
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

        interfaces, system_dns = collect_network_status()
        # A single interface fits comfortably without a large empty viewport;
        # reserve the taller size only when several cards may need scrolling.
        self.set_default_size(640, 400 if len(interfaces) <= 1 else 520)
        summary = Gtk.Label(
            label="检测到 %d 个活动网卡；内容较多时可滚动查看" % len(interfaces)
            if interfaces
            else "暂未检测到活动的 IPv4 网卡"
        )
        summary.set_xalign(0)
        summary.set_margin_top(7)
        summary.get_style_context().add_class("dialog-text")
        panel.pack_start(summary, False, False, 0)

        content = Gtk.Box(orientation=Gtk.Orientation.VERTICAL, spacing=10)
        content.set_margin_top(16)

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

        # Do not show a fixed-height empty scrolling viewport for the common
        # one-NIC case. With multiple cards, keep the bounded scrolling area
        # so the dialog remains usable on smaller displays.
        if len(interfaces) <= 1:
            panel.pack_start(content, False, False, 0)
        else:
            scroll = Gtk.ScrolledWindow()
            scroll.set_policy(Gtk.PolicyType.NEVER, Gtk.PolicyType.AUTOMATIC)
            scroll.set_shadow_type(Gtk.ShadowType.NONE)
            scroll.set_min_content_height(330)
            scroll.set_margin_top(16)
            scroll.get_style_context().add_class("network-scroll")
            content.set_margin_top(0)
            scroll.add(content)
            panel.pack_start(scroll, True, True, 0)

        footer = Gtk.Box(orientation=Gtk.Orientation.HORIZONTAL)
        footer.set_halign(Gtk.Align.END)
        footer.set_margin_top(16)
        close = Gtk.Button(label="知道了")
        close.get_style_context().add_class("dialog-ok")
        close.connect("clicked", lambda *_: self.destroy())
        footer.pack_start(close, False, False, 0)
        panel.pack_end(footer, False, False, 0)
        self.connect("key-press-event", self.on_key_press)
        self.connect("delete-event", close_window)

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
        state = Gtk.Label(label="活动")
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


class WebAccessWindow(Gtk.Window):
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
        footer.set_margin_top(24)
        refresh = Gtk.Button(label="刷新地址")
        refresh.get_style_context().add_class("secondary-button")
        refresh.connect("clicked", self.refresh_addresses)
        close = Gtk.Button(label="关闭")
        close.get_style_context().add_class("primary-button")
        close.connect("clicked", lambda *_: self.destroy())
        footer.pack_start(refresh, False, False, 0)
        footer.pack_start(close, False, False, 0)
        panel.pack_end(footer, False, False, 0)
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
        # Keep child dialogs alive while they are open.  The settings center
        # remains visible underneath them, so switching between settings no
        # longer tears down this window or starts a second GTK process.
        self.info_window = None
        self.url_window = None
        self.network_window = None
        self.web_window = None
        self.set_title("设置中心")
        self.set_default_size(820, 590)
        self.set_position(Gtk.WindowPosition.CENTER)
        self.set_resizable(False)
        self.set_decorated(False)
        self.set_type_hint(Gdk.WindowTypeHint.DIALOG)
        self.get_style_context().add_class("settings-window")
        make_rounded_window(self, radius=26, inset=14)

        panel = Gtk.Box(orientation=Gtk.Orientation.VERTICAL, spacing=0)
        panel.get_style_context().add_class("panel")
        panel.set_margin_start(14)
        panel.set_margin_end(14)
        panel.set_margin_top(14)
        panel.set_margin_bottom(14)
        self.add(panel)

        eyebrow = Gtk.Label(label="SCREEN KIOSK")
        eyebrow.set_xalign(0)
        eyebrow.get_style_context().add_class("eyebrow")
        panel.pack_start(eyebrow, False, False, 0)
        title = Gtk.Label(label="设置中心")
        title.set_xalign(0)
        title.set_margin_top(4)
        title.get_style_context().add_class("title")
        panel.pack_start(title, False, False, 0)
        subtitle = Gtk.Label(label="管理网络、屏幕地址与设备信息")
        subtitle.set_xalign(0)
        subtitle.set_margin_top(5)
        subtitle.set_margin_bottom(23)
        subtitle.get_style_context().add_class("subtitle")
        panel.pack_start(subtitle, False, False, 0)

        grid = Gtk.Grid(column_spacing=14, row_spacing=14)
        panel.pack_start(grid, True, True, 0)
        cards = [
            ("⚙", "网络设置", "配置 Wi‑Fi、有线网络、固定 IP 和 DNS", "network", ""),
            ("↗", "大屏设置", "修改启动后打开的大屏地址", "url", "green"),
            ("↕", "当前网络状态", "查看当前活动网卡和 IPv4 地址", "status", "amber"),
            ("i", "系统版本", "查看当前安装器和系统版本", "version", "violet"),
        ]
        for index, (glyph_text, name, description, action, color) in enumerate(cards):
            button = Gtk.Button()
            button.set_hexpand(True)
            button.set_vexpand(True)
            button.set_can_focus(False)
            button.get_style_context().add_class("card")
            content = Gtk.Box(orientation=Gtk.Orientation.HORIZONTAL, spacing=16)
            content.set_valign(Gtk.Align.CENTER)
            content.get_style_context().add_class("card-content")
            badge = Gtk.Box(orientation=Gtk.Orientation.VERTICAL)
            badge.set_halign(Gtk.Align.CENTER)
            badge.set_valign(Gtk.Align.CENTER)
            badge.get_style_context().add_class("icon-badge")
            if color:
                badge.get_style_context().add_class(color)
            glyph = Gtk.Label(label=glyph_text)
            glyph.set_xalign(0.5)
            glyph.set_yalign(0.5)
            glyph.get_style_context().add_class("glyph")
            if color:
                glyph.get_style_context().add_class(color)
            badge.pack_start(glyph, True, True, 0)
            content.pack_start(badge, False, False, 0)
            text_box = Gtk.Box(orientation=Gtk.Orientation.VERTICAL, spacing=5)
            text_box.set_valign(Gtk.Align.CENTER)
            card_title = Gtk.Label(label=name)
            card_title.set_xalign(0)
            card_title.get_style_context().add_class("card-title")
            card_text = Gtk.Label(label=description)
            card_text.set_xalign(0)
            card_text.set_line_wrap(True)
            card_text.set_max_width_chars(30)
            card_text.get_style_context().add_class("card-text")
            text_box.pack_start(card_title, False, False, 0)
            text_box.pack_start(card_text, False, False, 0)
            content.pack_start(text_box, True, True, 0)
            button.add(content)
            button.connect("clicked", self.activate, action)
            grid.attach(button, index % 2, index // 2, 1, 1)

        footer = Gtk.Box(orientation=Gtk.Orientation.HORIZONTAL, spacing=12)
        footer.set_margin_top(26)
        footer.get_style_context().add_class("footer")
        hint = Gtk.Label(label="按 Esc 也可以关闭此窗口")
        hint.set_xalign(0)
        hint.get_style_context().add_class("hint")
        footer.pack_start(hint, True, True, 0)
        close = Gtk.Button(label="关闭")
        close.get_style_context().add_class("close-button")
        close.connect("clicked", lambda *_: self.destroy())
        footer.pack_end(close, False, False, 0)
        panel.pack_end(footer, False, False, 0)
        self.connect("key-press-event", self.on_key_press)
        self.connect("delete-event", close_window)
        self.connect("destroy", self.destroy_children)

    def destroy_children(self, *_args):
        for child in (self.info_window, self.url_window, self.network_window, self.web_window):
            if child is not None:
                child.destroy()

    def active_window(self):
        for child in (self.network_window, self.url_window, self.info_window):
            if child is not None and child.get_visible():
                return child.active_window() if hasattr(child, "active_window") else child
        return self

    def show_child(self, name, factory):
        child = getattr(self, name)
        if child is not None and child.get_visible():
            present_window(child.active_window() if hasattr(child, "active_window") else child)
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

    def activate(self, _button, action):
        if action in ("status", "version"):
            self.show_info(action)
            return
        if action == "url":
            self.show_child("url_window", lambda: UrlEditor(self))
            return
        if action == "network":
            self.show_child("network_window", lambda: NetworkMenu(self))
            return
        if action == "webcontrol":
            self.show_child("web_window", lambda: WebAccessWindow(self))
            return

    def show_info(self, action):
        if action == "status":
            self.show_child("info_window", lambda: NetworkStatusWindow(self))
            return
        else:
            try:
                with open("/var/lib/screen-kiosk/version", encoding="utf-8") as version_file:
                    text = version_file.read().strip()
            except OSError:
                text = "版本信息不可用"
            title = "系统版本"
            self.show_child("info_window", lambda: InfoWindow(self, title, text))


class UrlEditor(Gtk.Window):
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
        panel.pack_start(self.error, False, False, 0)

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

        footer = Gtk.Box(orientation=Gtk.Orientation.HORIZONTAL, spacing=10)
        footer.set_halign(Gtk.Align.END)
        footer.set_margin_top(22)
        cancel = Gtk.Button(label="取消")
        cancel.get_style_context().add_class("secondary-button")
        cancel.connect("clicked", lambda *_: self.destroy())
        save = Gtk.Button(label="保存")
        save.get_style_context().add_class("primary-button")
        save.connect("clicked", self.save)
        footer.pack_start(cancel, False, False, 0)
        footer.pack_start(save, False, False, 0)
        panel.pack_end(footer, False, False, 0)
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
        value = self.entry.get_text().strip()
        try:
            parsed = urlsplit(value)
            port = parsed.port
            valid = not value or (parsed.scheme in ('http', 'https') and bool(parsed.hostname)
                                  and not any(char.isspace() or ord(char) < 32 or ord(char) == 127 for char in value))
        except ValueError:
            valid = False
        if not valid:
            self.error.set_text("请输入包含有效主机名的完整 http:// 或 https:// 地址")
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


def wifi_device():
    result = subprocess.run(
        ["nmcli", "-t", "-f", "DEVICE,TYPE", "device", "status"],
        capture_output=True,
        text=True,
    )
    for line in result.stdout.splitlines():
        device, _, kind = line.partition(":")
        if kind == "wifi" and device:
            return device
    return ""


class PasswordEditor(Gtk.Window):
    def __init__(self, parent, ssid, device):
        super().__init__()
        self.ssid, self.device, self.parent_window = ssid, device, parent
        self.set_title("连接 Wi‑Fi")
        self.set_default_size(530, 300)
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
        self.add(panel)
        title = Gtk.Label(label="连接 Wi‑Fi")
        title.set_xalign(0)
        title.get_style_context().add_class("dialog-title")
        panel.pack_start(title, False, False, 0)
        text = Gtk.Label(label="请输入“%s”的密码（开放网络可留空）" % ssid)
        text.set_xalign(0)
        text.set_margin_top(8)
        text.get_style_context().add_class("dialog-text")
        panel.pack_start(text, False, False, 0)
        self.entry = Gtk.Entry()
        self.entry.set_visibility(False)
        self.entry.set_activates_default(True)
        self.entry.set_margin_top(20)
        self.entry.get_style_context().add_class("form-entry")
        panel.pack_start(self.entry, False, False, 0)
        self.error = Gtk.Label()
        self.error.set_xalign(0)
        self.error.set_margin_top(7)
        self.error.get_style_context().add_class("error-text")
        panel.pack_start(self.error, False, False, 0)
        footer = Gtk.Box(orientation=Gtk.Orientation.HORIZONTAL, spacing=10)
        footer.set_halign(Gtk.Align.END)
        footer.set_margin_top(22)
        cancel = Gtk.Button(label="取消")
        cancel.get_style_context().add_class("secondary-button")
        cancel.connect("clicked", lambda *_: self.destroy())
        connect = Gtk.Button(label="连接")
        connect.get_style_context().add_class("primary-button")
        connect.connect("clicked", self.connect_wifi)
        footer.pack_start(cancel, False, False, 0)
        footer.pack_start(connect, False, False, 0)
        panel.pack_end(footer, False, False, 0)
        self.set_default(connect)
        self.connect("delete-event", close_window)
        self.connect("key-press-event", self.on_key_press)

    def on_key_press(self, _widget, event):
        if event.keyval == Gdk.KEY_Escape:
            return close_window(self)
        return False

    def connect_wifi(self, _button):
        args = ["nmcli", "device", "wifi", "connect", self.ssid, "ifname", self.device]
        password = self.entry.get_text()
        if password:
            args += ["password", password]
        result = subprocess.run(args, capture_output=True, text=True)
        if result.returncode != 0:
            self.error.set_text("连接失败，请检查密码后重试")
            return
        self.destroy()
        self.info_window = InfoWindow(self.parent_window, "Wi‑Fi 已连接", "已连接到“%s”。" % self.ssid)
        self.info_window.show_all()


class WifiChooser(Gtk.Window):
    def __init__(self, parent):
        super().__init__()
        self.parent_window = parent
        self._closed = False
        self.set_title("选择 Wi‑Fi")
        self.set_default_size(620, 470)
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
        self.add(panel)
        title = Gtk.Label(label="选择 Wi‑Fi")
        title.set_xalign(0)
        title.get_style_context().add_class("dialog-title")
        panel.pack_start(title, False, False, 0)
        self.status = Gtk.Label(label="正在扫描附近的 Wi‑Fi…")
        self.status.set_xalign(0)
        self.status.set_margin_top(7)
        self.status.get_style_context().add_class("dialog-text")
        panel.pack_start(self.status, False, False, 0)
        scroll = Gtk.ScrolledWindow()
        scroll.set_policy(Gtk.PolicyType.NEVER, Gtk.PolicyType.AUTOMATIC)
        scroll.set_min_content_height(270)
        scroll.set_margin_top(16)
        self.list_box = Gtk.Box(orientation=Gtk.Orientation.VERTICAL, spacing=8)
        scroll.add(self.list_box)
        panel.pack_start(scroll, True, True, 0)
        footer = Gtk.Box(orientation=Gtk.Orientation.HORIZONTAL)
        footer.set_halign(Gtk.Align.END)
        footer.set_margin_top(16)
        close = Gtk.Button(label="取消")
        close.get_style_context().add_class("secondary-button")
        close.connect("clicked", lambda *_: self.destroy())
        footer.pack_start(close, False, False, 0)
        panel.pack_end(footer, False, False, 0)
        self.connect("delete-event", close_window)
        self.connect("destroy", self.on_destroy)
        GLib.idle_add(self.load_networks)

    def load_networks(self):
        self.status.set_text("正在扫描附近的 Wi‑Fi…")
        # `nmcli ... --rescan yes` may take several seconds. Run it away from
        # GTK's main loop so the chooser appears immediately and remains
        # clickable while the scan is in progress.
        threading.Thread(target=self.scan_networks, daemon=True).start()
        return False

    def scan_networks(self):
        device = wifi_device()
        if not device:
            GLib.idle_add(self.finish_scan, "", [], "未检测到可用的 Wi‑Fi 设备")
            return
        try:
            result = subprocess.run(
                ["nmcli", "-t", "-f", "SSID", "device", "wifi", "list", "--rescan", "yes"],
                capture_output=True,
                text=True,
                timeout=20,
                check=False,
            )
        except (OSError, subprocess.TimeoutExpired):
            GLib.idle_add(self.finish_scan, device, [], "Wi‑Fi 扫描超时，请稍后重试")
            return
        names = sorted({line.strip() for line in result.stdout.splitlines() if line.strip()})
        message = "" if names else "没有扫描到 Wi‑Fi，请稍后重试"
        GLib.idle_add(self.finish_scan, device, names, message)

    def finish_scan(self, device, names, message):
        if self._closed:
            return False
        if message:
            self.status.set_text(message)
            return False
        self.status.set_text("请选择要连接的网络")
        for name in names:
            button = Gtk.Button()
            button.set_halign(Gtk.Align.FILL)
            button.get_style_context().add_class("network-row")
            content = Gtk.Box(orientation=Gtk.Orientation.HORIZONTAL)
            content.get_style_context().add_class("option-content")
            label = Gtk.Label(label=name)
            label.set_xalign(0)
            label.get_style_context().add_class("option-title")
            content.pack_start(label, True, True, 0)
            arrow = Gtk.Label(label="›")
            arrow.get_style_context().add_class("option-text")
            content.pack_end(arrow, False, False, 0)
            button.add(content)
            button.connect("clicked", self.select_network, name, device)
            self.list_box.pack_start(button, False, False, 0)
        self.list_box.show_all()
        return False

    def on_destroy(self, *_args):
        self._closed = True

    def select_network(self, _button, ssid, device):
        self.set_sensitive(False)
        self.password_window = PasswordEditor(self, ssid, device)
        self.password_window.connect("destroy", self.password_finished)
        self.password_window.show_all()

    def password_finished(self, *_args):
        if not self._closed:
            self.set_sensitive(True)
            self.present()


class NetworkConfigWindow(Gtk.Window):
    """Small DHCP/static editor for one NetworkManager device."""

    def __init__(self, parent, device):
        super().__init__()
        self.parent_window = parent
        self.device = device
        self.connection = self._connection_name()
        self.set_title("网络参数设置")
        self.set_default_size(620, 520)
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
        subtitle = Gtk.Label(label="设备：%s    连接：%s" % (device, self.connection or "未连接"))
        subtitle.set_xalign(0)
        subtitle.set_margin_top(7)
        subtitle.get_style_context().add_class("dialog-text")
        panel.pack_start(subtitle, False, False, 0)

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
            panel.pack_start(row, False, False, 0)
        self.error = Gtk.Label()
        self.error.set_xalign(0)
        self.error.set_margin_top(10)
        self.error.get_style_context().add_class("error-text")
        panel.pack_start(self.error, False, False, 0)
        footer = Gtk.Box(orientation=Gtk.Orientation.HORIZONTAL, spacing=10)
        footer.set_halign(Gtk.Align.END)
        footer.set_margin_top(22)
        cancel = Gtk.Button(label="取消")
        cancel.get_style_context().add_class("secondary-button")
        cancel.connect("clicked", lambda *_: self.destroy())
        save = Gtk.Button(label="保存")
        save.get_style_context().add_class("primary-button")
        save.connect("clicked", self.save)
        footer.pack_start(cancel, False, False, 0)
        footer.pack_start(save, False, False, 0)
        panel.pack_end(footer, False, False, 0)
        self.set_default(save)
        self.connect("delete-event", close_window)
        self.connect("key-press-event", self.on_key_press)
        self._load_values()

    def _is_wifi(self):
        return subprocess.run(["nmcli", "-g", "GENERAL.TYPE", "device", "show", self.device], capture_output=True, text=True, check=False).stdout.strip() == "wifi"

    def _connection_name(self):
        return subprocess.run(["nmcli", "-g", "GENERAL.CONNECTION", "device", "show", self.device], capture_output=True, text=True, check=False).stdout.strip()

    def _load_values(self):
        if not self.connection or self.connection == "--":
            return
        data = {}
        for key in ("ipv4.method", "ipv4.addresses", "ipv4.gateway", "ipv4.dns"):
            data[key] = subprocess.run(["nmcli", "-g", key, "connection", "show", self.connection], capture_output=True, text=True, check=False).stdout.strip()
        self.method.set_active_id("manual" if data.get("ipv4.method") == "manual" else "auto")
        address = data.get("ipv4.addresses", "")
        if "/" in address:
            address, prefix = address.split("/", 1)
            self.fields["prefix"].set_text(prefix)
        self.fields["address"].set_text(address)
        self.fields["gateway"].set_text(data.get("ipv4.gateway", ""))
        self.fields["dns"].set_text(data.get("ipv4.dns", "").replace(",", " "))
        self._method_changed()

    def _method_changed(self, *_args):
        active = self.method.get_active_id() == "manual"
        for entry in self.fields.values():
            entry.set_sensitive(active)

    def save(self, _button):
        if not self.connection or self.connection == "--":
            self.error.set_text("当前网卡没有活动连接，请先连接网络")
            return
        args = ["nmcli", "connection", "modify", self.connection]
        if self.method.get_active_id() == "auto":
            args += ["ipv4.method", "auto", "ipv4.addresses", "", "ipv4.gateway", "", "ipv4.dns", ""]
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
            args += ["ipv4.method", "manual", "ipv4.addresses", address + "/" + prefix, "ipv4.gateway", gateway, "ipv4.dns", dns]
        result = subprocess.run(args, capture_output=True, text=True, check=False)
        if result.returncode != 0:
            self.error.set_text("保存失败，请检查 IP、掩码、网关和 DNS 格式")
            return
        activated = subprocess.run(["nmcli", "connection", "up", self.connection], capture_output=True, text=True, check=False)
        if activated.returncode != 0:
            self.error.set_text("网络参数已保存，但连接未能启用；请检查网络设置后重试")
            return
        self.destroy()

    def on_key_press(self, _widget, event):
        if event.keyval == Gdk.KEY_Escape:
            return close_window(self)
        return False


class NetworkMenu(Gtk.Window):
    def __init__(self, parent=None):
        super().__init__()
        self.wifi_window = self.config_window = self.server_window = self.info_window = None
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
        panel = Gtk.Box(orientation=Gtk.Orientation.VERTICAL, spacing=0)
        panel.get_style_context().add_class("panel")
        self.add(panel)
        title = Gtk.Label(label="网络设置")
        title.set_xalign(0)
        title.get_style_context().add_class("title")
        panel.pack_start(title, False, False, 0)
        subtitle = Gtk.Label(label="选择要进行的网络操作")
        subtitle.set_xalign(0)
        subtitle.set_margin_top(6)
        subtitle.set_margin_bottom(18)
        subtitle.get_style_context().add_class("subtitle")
        panel.pack_start(subtitle, False, False, 0)
        grid = Gtk.Grid(column_spacing=12, row_spacing=12)
        panel.pack_start(grid, True, True, 0)
        options = [
            ("⌁", "连接 Wi‑Fi", "扫描并选择附近的无线网络", self.open_wifi, "green"),
            ("◌", "无线网络参数", "设置无线网的 DHCP、IP、网关和 DNS", self.open_wifi_config, "amber"),
            ("⚙", "有线网络参数", "设置有线网的 DHCP、IP、网关和 DNS", self.open_wired_config, ""),
            ("⇄", "运维服务端", "设置服务端地址并查看 Gateway 状态", self.open_server_config, "violet"),
        ]
        for i, (glyph_text, name, text, callback, color) in enumerate(options):
            button = Gtk.Button()
            button.set_hexpand(True)
            button.set_vexpand(True)
            button.get_style_context().add_class("option-card")
            content = Gtk.Box(orientation=Gtk.Orientation.HORIZONTAL, spacing=14)
            content.set_valign(Gtk.Align.CENTER)
            content.get_style_context().add_class("option-content")
            badge = Gtk.Box(orientation=Gtk.Orientation.VERTICAL)
            badge.set_halign(Gtk.Align.CENTER)
            badge.set_valign(Gtk.Align.CENTER)
            badge.get_style_context().add_class("icon-badge")
            if color:
                badge.get_style_context().add_class(color)
            glyph = Gtk.Label(label=glyph_text)
            glyph.get_style_context().add_class("glyph")
            if color:
                glyph.get_style_context().add_class(color)
            badge.pack_start(glyph, True, True, 0)
            content.pack_start(badge, False, False, 0)
            text_box = Gtk.Box(orientation=Gtk.Orientation.VERTICAL, spacing=4)
            text_box.set_valign(Gtk.Align.CENTER)
            heading = Gtk.Label(label=name)
            heading.set_xalign(0)
            heading.get_style_context().add_class("option-title")
            detail = Gtk.Label(label=text)
            detail.set_xalign(0)
            detail.get_style_context().add_class("option-text")
            text_box.pack_start(heading, False, False, 0)
            text_box.pack_start(detail, False, False, 0)
            content.pack_start(text_box, True, True, 0)
            button.add(content)
            button.connect("clicked", lambda _b, fn=callback: fn())
            grid.attach(button, i % 2, i // 2, 1, 1)
        footer = Gtk.Box(orientation=Gtk.Orientation.HORIZONTAL)
        footer.set_halign(Gtk.Align.END)
        footer.set_margin_top(22)
        close = Gtk.Button(label="关闭")
        close.get_style_context().add_class("close-button")
        close.connect("clicked", lambda *_: self.destroy())
        footer.pack_start(close, False, False, 0)
        panel.pack_end(footer, False, False, 0)
        self.connect("key-press-event", self.on_key_press)
        self.connect("delete-event", close_window)
        self.connect("destroy", self.destroy_children)

    def destroy_children(self, *_args):
        for child in (self.wifi_window, self.config_window, self.server_window, self.info_window):
            if child is not None:
                child.destroy()

    def active_window(self):
        for child in (self.wifi_window, self.config_window, self.server_window, self.info_window):
            if child is not None and child.get_visible():
                return child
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

    def open_wifi_config(self):
        self._open_config(wifi_device())

    def open_wired_config(self):
        result = subprocess.run(["nmcli", "-t", "-f", "DEVICE,TYPE", "device", "status"], capture_output=True, text=True, check=False)
        device = next((line.split(":", 1)[0] for line in result.stdout.splitlines() if ":ethernet" in line), "")
        self._open_config(device)

    def open_server_config(self):
        self.show_child("server_window", lambda: ServerConfigWindow(self))


class ServerConfigWindow(Gtk.Window):
    """Configure the central server URL without requiring a local backend."""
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
        detail = Gtk.Label(label="终端将主动连接服务端，绑定和网段配置在服务端完成")
        detail.set_xalign(0); detail.set_margin_top(6); detail.get_style_context().add_class("dialog-text")
        panel.pack_start(detail, False, False, 0)
        label = Gtk.Label(label="服务端地址")
        label.set_xalign(0); label.set_margin_top(22); label.get_style_context().add_class("form-label")
        panel.pack_start(label, False, False, 0)
        self.entry = Gtk.Entry(); self.entry.get_style_context().add_class("form-entry")
        self.entry.set_placeholder_text("例如：https://ops.example.edu.cn")
        self.entry.set_margin_top(7)
        try:
            with open(self.CONFIG_FILE, encoding="utf-8") as f: self.entry.set_text(f.read().strip())
        except OSError:
            try:
                import json
                with open(self.AGENT_CONFIG_FILE, encoding="utf-8") as f:
                    configured = json.load(f).get("server", {}).get("url", "")
                self.entry.set_text(str(configured).strip())
            except (OSError, ValueError, AttributeError):
                pass
        # Keep the configured address visible without selecting the whole value
        # when the dialog receives its initial focus.
        GLib.idle_add(self.clear_entry_selection)
        panel.pack_start(self.entry, False, False, 0)
        self.status = Gtk.Label(); self.status.set_xalign(0); self.status.set_line_wrap(False); self.status.set_use_markup(True); self.status.set_margin_top(15)
        self.status.get_style_context().add_class("network-note"); panel.pack_start(self.status, False, False, 0)
        self.refresh_status()
        footer = Gtk.Box(orientation=Gtk.Orientation.HORIZONTAL, spacing=10); footer.set_halign(Gtk.Align.END); footer.set_margin_top(22)
        cancel = Gtk.Button(label="关闭"); cancel.get_style_context().add_class("secondary-button"); cancel.connect("clicked", lambda *_: self.destroy())
        save = Gtk.Button(label="保存并连接"); save.get_style_context().add_class("primary-button"); save.connect("clicked", self.save)
        footer.pack_end(save, False, False, 0); footer.pack_end(cancel, False, False, 0); panel.pack_end(footer, False, False, 0)
        self.connect("key-press-event", self.on_key_press); self.connect("delete-event", close_window)
        self._save_started = None
        self._status_timer = GLib.timeout_add(1200, self.check_save_result)
        self.connect("destroy", self.stop_status_timer)

    def clear_entry_selection(self):
        self.entry.select_region(0, 0)
        self.entry.set_position(-1)
        return False

    def connection_state(self):
        # The Agent refreshes connected only when the server acknowledges it.
        try:
            confirmed_at = os.stat(os.path.join(self.STATE_DIR, "connected")).st_mtime
            active = 0 <= time.time() - confirmed_at < 65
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
            text = "连接状态：<span foreground=\"#d64545\">未连接</span>"
        else:
            text = "连接状态：已连接　绑定状态：" + ("已绑定" if bound else "<span foreground=\"#d64545\">未绑定</span>")
        self.status.set_markup(text)

    def check_save_result(self):
        active, bound = self.connection_state()
        if self._save_started is not None and active and bound:
            self._status_timer = None
            self.destroy()
            return False
        self.refresh_status()
        return True

    def save(self, _button):
        value = self.entry.get_text().strip()
        if "://" not in value:
            value = "http://" + value
        try:
            parsed = urlsplit(value)
            if (parsed.scheme not in ("http", "https") or not parsed.hostname
                    or parsed.username is not None or parsed.password is not None
                    or parsed.netloc.endswith(":")
                    or parsed.query or parsed.fragment
                    or any(c.isspace() or ord(c) < 32 or c == "\\" for c in value)
                    or parsed.port is not None and not 1 <= parsed.port <= 65535):
                raise ValueError("invalid server URL")
            value = urlunsplit((parsed.scheme, parsed.netloc, parsed.path.rstrip("/"), "", ""))
        except ValueError:
            self.status.set_text("请输入有效的服务端地址，例如 192.168.1.218:18080")
            return
        try:
            os.makedirs(self.CONFIG_DIR, mode=0o700, exist_ok=True)
            temporary = self.CONFIG_FILE + ".tmp"
            with open(temporary, "w", encoding="utf-8") as f:
                f.write(value + "\n")
            os.chmod(temporary, 0o600)
            os.replace(temporary, self.CONFIG_FILE)
        except OSError as exc:
            self.status.set_text("保存失败：" + str(exc)); return
        # Do not block the GTK main loop while systemd restarts the agent;
        # systemctl may wait on a slow network teardown.
        self.entry.set_text(value)
        self.entry.set_position(-1)
        self._save_started = time.time()
        subprocess.Popen(["systemctl", "--no-block", "restart", "canteen-agent.service"],
                         stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL,
                         start_new_session=True)
        self.status.set_text("服务端地址已保存，正在连接并等待服务端绑定")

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
