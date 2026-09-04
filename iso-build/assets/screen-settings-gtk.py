#!/usr/bin/env python3
"""Modern, self-contained settings panel for the screen kiosk."""

import os
import subprocess

import gi

gi.require_version("Gtk", "3.0")
gi.require_version("Gdk", "3.0")
from gi.repository import Gdk, GLib, Gtk


CSS = b"""
* {
  font-family: "Noto Sans CJK SC", "Noto Sans", sans-serif;
}
window.settings-window {
  background-color: rgba(0, 0, 0, 0);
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
.card:hover, .card:focus {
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
.icon-badge.green {
  background-color: #e8f7f1;
}
.glyph.green {
  color: #258b68;
}
.icon-badge.amber {
  background-color: #fff4df;
}
.glyph.amber {
  color: #ba7711;
}
.icon-badge.violet {
  background-color: #f0ebff;
}
.glyph.violet {
  color: #7359c7;
}
.footer {
  border-top: 1px solid #e4e9f0;
  padding-top: 18px;
}
.hint {
  color: #8a96a6;
  font-size: 12px;
}
.close-button {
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
.close-button:hover, .close-button:focus {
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
.dialog-ok {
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
.dialog-ok:hover, .dialog-ok:focus {
  background-color: #245eaf;
}
"""


def apply_css():
    provider = Gtk.CssProvider()
    provider.load_from_data(CSS)
    screen = Gdk.Screen.get_default()
    Gtk.StyleContext.add_provider_for_screen(
        screen, provider, Gtk.STYLE_PROVIDER_PRIORITY_APPLICATION + 400
    )


def enable_transparent_window(window):
    screen = window.get_screen()
    visual = screen.get_rgba_visual()
    if visual is not None:
        window.set_visual(visual)
        window.set_app_paintable(True)


class Settings(Gtk.Window):
    def __init__(self):
        Gtk.Window.__init__(self)
        self.set_title("设置中心")
        self.set_default_size(820, 590)
        self.set_position(Gtk.WindowPosition.CENTER)
        self.set_resizable(False)
        self.set_decorated(False)
        self.set_type_hint(Gdk.WindowTypeHint.DIALOG)
        self.get_style_context().add_class("settings-window")
        enable_transparent_window(self)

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

        grid = Gtk.Grid()
        grid.set_column_spacing(14)
        grid.set_row_spacing(14)
        panel.pack_start(grid, True, True, 0)

        cards = [
            (
                "⚙",
                "网络设置",
                "配置 Wi‑Fi、有线网络、固定 IP 和 DNS",
                "/usr/local/bin/open-network-settings",
                "",
            ),
            (
                "↗",
                "大屏网址设置",
                "修改启动后打开的大屏地址",
                "/usr/local/bin/configure-display-url",
                "green",
            ),
            (
                "↕",
                "当前网络状态",
                "查看当前活动网卡和 IPv4 地址",
                "status",
                "amber",
            ),
            (
                "i",
                "系统版本",
                "查看当前安装器和系统版本",
                "version",
                "violet",
            ),
        ]
        for index, (icon_name, name, description, action, color) in enumerate(cards):
            button = Gtk.Button()
            button.set_hexpand(True)
            button.set_vexpand(True)
            button.set_can_focus(True)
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
            glyph = Gtk.Label(label=icon_name)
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
        close.set_can_focus(True)
        close.get_style_context().add_class("close-button")
        close.connect("clicked", self.close)
        footer.pack_end(close, False, False, 0)
        panel.pack_end(footer, False, False, 0)

        self.connect("key-press-event", self.on_key_press)
        self.connect("delete-event", self.close)

    def close(self, *_args):
        self.destroy()
        return True

    def on_key_press(self, _widget, event):
        if event.keyval == Gdk.KEY_Escape:
            return self.close()
        return False

    def activate(self, _button, action):
        if action in ("status", "version"):
            self.show_info(action)
            return
        self.hide()
        try:
            child = subprocess.Popen([action], env=os.environ.copy())
            GLib.child_watch_add(GLib.PRIORITY_DEFAULT, child.pid, self.child_finished)
        except OSError as exc:
            self.show_all()
            self.show_info_text("无法打开设置", str(exc))

    def child_finished(self, _pid, _status):
        if not self.get_visible():
            self.show_all()
            self.present()

    def show_info(self, action):
        if action == "status":
            text = subprocess.run(
                "ip -o -4 addr show scope global | awk '{split($4,a,\"/\"); printf \"%s：%s\\n\",$2,a[1]}'",
                shell=True,
                text=True,
                capture_output=True,
            ).stdout.strip() or "未获取到 IPv4 地址"
            title = "当前网络状态"
        else:
            try:
                with open("/var/lib/screen-kiosk/version", encoding="utf-8") as version_file:
                    text = version_file.read().strip()
            except OSError:
                text = "版本信息不可用"
            title = "系统版本"
        self.show_info_text(title, text)

    def show_info_text(self, title, text):
        dialog = Gtk.Window()
        dialog.set_title(title)
        dialog.set_default_size(500, 270)
        dialog.set_resizable(False)
        dialog.set_decorated(False)
        dialog.set_type_hint(Gdk.WindowTypeHint.DIALOG)
        dialog.set_transient_for(self)
        dialog.set_modal(True)
        dialog.get_style_context().add_class("settings-window")
        enable_transparent_window(dialog)

        panel = Gtk.Box(orientation=Gtk.Orientation.VERTICAL, spacing=0)
        panel.set_margin_start(14)
        panel.set_margin_end(14)
        panel.set_margin_top(14)
        panel.set_margin_bottom(14)
        panel.get_style_context().add_class("dialog-panel")
        dialog.add(panel)
        heading = Gtk.Label(label=title)
        heading.set_xalign(0)
        heading.get_style_context().add_class("dialog-title")
        panel.pack_start(heading, False, False, 0)
        body = Gtk.Label(label=text)
        body.set_xalign(0)
        body.set_yalign(0)
        body.set_selectable(True)
        body.set_line_wrap(True)
        body.set_margin_top(18)
        body.get_style_context().add_class("dialog-text")
        panel.pack_start(body, True, True, 0)
        ok = Gtk.Button(label="知道了")
        ok.set_halign(Gtk.Align.END)
        ok.set_margin_top(18)
        ok.get_style_context().add_class("dialog-ok")
        ok.connect("clicked", lambda *_: dialog.destroy())
        panel.pack_end(ok, False, False, 0)
        dialog.connect(
            "key-press-event",
            lambda _w, event: dialog.destroy() if event.keyval == Gdk.KEY_Escape else False,
        )
        dialog.show_all()


Gtk.init([])
apply_css()
window = Settings()
window.show_all()
Gtk.main()
