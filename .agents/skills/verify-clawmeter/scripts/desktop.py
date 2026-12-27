"""A desktop without a screen: a private message bus, a panel that holds the tray
icon and opens its menu, and a notification service that remembers what it was told.

It stands where a Linux panel stands, so the program's own icon, tooltip, menu and
notices are read and clicked as sent. How a certain panel paints them is not seen here.
"""
import struct
import subprocess
import threading
import time
import zlib

from jeepney import DBusAddress, HeaderFields, MessageType, new_error, new_method_call, new_method_return
from jeepney.bus_messages import message_bus
from jeepney.io.blocking import open_dbus_connection

BUS = '''<!DOCTYPE busconfig PUBLIC "-//freedesktop//DTD D-Bus Bus Configuration 1.0//EN"
 "http://www.freedesktop.org/standards/dbus/1.0/busconfig.dtd">
<busconfig><type>session</type><apparmor mode="disabled"/><listen>unix:path=%s</listen><auth>EXTERNAL</auth>
<policy context="default"><allow send_destination="*" eavesdrop="true"/><allow eavesdrop="true"/><allow own="*"/></policy>
</busconfig>'''


class Desktop:
    def __init__(self, computer):
        self.computer = computer
        folder = computer.home / "tmp"
        (folder / "bus.conf").write_text(BUS % (folder / "bus"))
        self.bus = subprocess.Popen(["dbus-daemon", "--nofork", "--config-file", str(folder / "bus.conf")],
                                    stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
        self.address = f"unix:path={folder / 'bus'}"
        wait_for(self.bus_answers, 20, "the private message bus did not start")
        computer.env["DBUS_SESSION_BUS_ADDRESS"] = self.address
        computer.env["XDG_CURRENT_DESKTOP"] = "KDE"
        self.notices, self.item, self.tray = [], None, None
        self.server = open_dbus_connection(self.address)
        self.client = open_dbus_connection(self.address)
        for name in ("org.kde.StatusNotifierWatcher", "org.freedesktop.Notifications"):
            self.server.send_and_get_reply(message_bus.RequestName(name))
        threading.Thread(target=self.serve, daemon=True).start()

    def bus_answers(self):
        """Its file appears a moment before it listens."""
        try:
            open_dbus_connection(self.address).close()
            return True
        except OSError:
            return False

    def serve(self):
        while True:
            try:
                message = self.server.receive()
            except Exception:  # the bus is gone: the journey is over
                return
            if message.header.message_type != MessageType.method_call:
                continue
            fields = message.header.fields
            interface, member = fields.get(HeaderFields.interface), fields.get(HeaderFields.member)
            reply = new_error(message, "org.freedesktop.DBus.Error.UnknownMethod")
            if member == "RegisterStatusNotifierItem":
                self.item = fields[HeaderFields.sender]
                reply = new_method_return(message)
            elif interface == "org.freedesktop.Notifications" and member == "Notify":
                body = message.body
                self.notices.append({"title": body[3], "text": body[4], "urgency": body[6].get("urgency", ("y", 1))[1]})
                reply = new_method_return(message, "u", (len(self.notices),))
            elif member == "GetCapabilities":
                reply = new_method_return(message, "as", (["body"],))
            elif member == "GetServerInformation":
                reply = new_method_return(message, "ssss", ("recorder", "none", "1", "1.2"))
            elif member == "Get":
                value = {"IsStatusNotifierHostRegistered": ("b", True), "ProtocolVersion": ("i", 0),
                         "RegisteredStatusNotifierItems": ("as", [self.item] if self.item else [])}.get(message.body[1])
                if value:
                    reply = new_method_return(message, "v", (value,))
            self.server.send(reply)

    def call(self, path, interface, member, signature=None, body=()):
        address = DBusAddress(path, bus_name=self.item, interface=interface)
        reply = self.client.send_and_get_reply(new_method_call(address, member, signature, body), timeout=10)
        if reply.header.message_type == MessageType.error:
            raise RuntimeError(f"{member}: {reply.body}")
        return reply.body

    def start_tray(self, program=None, *more):
        from computer import PROGRAM
        self.item = None
        self.log = open(self.computer.evidence / "tray-output.txt", "ab")
        self.tray = subprocess.Popen([str(program or PROGRAM), "tray", *more], env=self.computer.env,
                                     cwd=self.computer.home, stdout=self.log, stderr=self.log)
        wait_for(lambda: self.item, 6, "the tray icon did not appear")

    def property(self, name):
        return self.call("/StatusNotifierItem", "org.freedesktop.DBus.Properties", "Get", "ss",
                         ("org.kde.StatusNotifierItem", name))[0][1]

    def tooltip(self):
        _, _, title, text = self.property("ToolTip")
        return f"{title}\n{text}"

    def menu(self):
        """The visible entries as (id, words, properties, entries below), in order."""
        _, (_, _, children) = self.call(self.property("Menu"), "com.canonical.dbusmenu", "GetLayout", "iias", (0, -1, []))

        def entries(items):
            found = []
            for _, (number, properties, below) in items:
                plain = {k: v[1] for k, v in properties.items()}
                if plain.get("visible", True) and plain.get("type") != "separator":
                    found.append((number, plain.get("label", "").replace("__", "_"), plain, entries(below)))
            return found
        return entries(children)

    def words(self):
        def lines(items, depth=0):
            for _, words, plain, below in items:
                state = {1: "[x] ", 0: "[ ] "}.get(plain.get("toggle-state"), "") if plain.get("toggle-type") else ""
                yield "  " * depth + state + words + ("" if plain.get("enabled", True) else "  (not clickable)")
                yield from lines(below, depth + 1)
        return "\n".join(lines(self.menu()))

    def find(self, start):
        def search(items):
            for item in items:
                if item[1].strip().startswith(start):
                    return item
                below = search(item[3])
                if below:
                    return below
            return None
        return search(self.menu())

    def click(self, start):
        item = self.find(start)
        if item is None:
            raise RuntimeError(f"the menu has no entry {start!r}:\n{self.words()}")
        if not item[2].get("enabled", True):
            raise RuntimeError(f"the entry {start!r} cannot be clicked")
        self.call(self.property("Menu"), "com.canonical.dbusmenu", "Event", "isvu",
                  (item[0], "clicked", ("i", 0), int(time.time())))

    def picture(self):
        """The icon as sent, as (width, height, RGBA bytes), the largest size."""
        pixmaps = self.property("IconPixmap")
        width, height, argb = max(pixmaps, key=lambda p: p[0])
        argb = bytes(argb)
        rgba = bytearray(len(argb))
        rgba[0::4], rgba[1::4], rgba[2::4], rgba[3::4] = argb[1::4], argb[2::4], argb[3::4], argb[0::4]
        return width, height, bytes(rgba)

    def keep_picture(self, name):
        width, height, rgba = self.picture()
        rows = b"".join(b"\0" + rgba[i * width * 4:(i + 1) * width * 4] for i in range(height))
        chunk = lambda kind, data: struct.pack(">I", len(data)) + kind + data + struct.pack(">I", zlib.crc32(kind + data))
        (self.computer.evidence / name).write_bytes(
            b"\x89PNG\r\n\x1a\n" + chunk(b"IHDR", struct.pack(">IIBBBBB", width, height, 8, 6, 0, 0, 0)) +
            chunk(b"IDAT", zlib.compress(rows)) + chunk(b"IEND", b""))

    def keep(self, name):
        self.computer.keep(name, f"tooltip:\n{self.tooltip()}\n\nmenu:\n{self.words()}\n\nnotices:\n" +
                           "\n".join(map(str, self.notices)) + "\n")

    def stop_tray(self):
        if self.tray and self.tray.poll() is None:
            self.tray.terminate()
            try:
                self.tray.wait(5)
            except subprocess.TimeoutExpired:
                self.tray.kill()
                self.tray.wait()

    def close(self):
        self.stop_tray()
        self.bus.terminate()
        self.bus.wait()


def wait_for(ready, seconds, problem):
    """Wait until ready() is true. An error inside it counts as not yet."""
    end, last = time.time() + seconds, ""
    while time.time() < end:
        try:
            value = ready()
            if value:
                return value
        except Exception as error:
            last = f": {error}"
        time.sleep(0.05)
    raise RuntimeError(problem + last)
