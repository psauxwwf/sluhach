// sluhach live dictation helper.
//
// Reads recognized text segments from stdin and types them into the window
// that currently has keyboard focus, using the xdg-desktop-portal
// RemoteDesktop interface. The protocol is line based: every stdin line is
// "t <base64>", where the base64 payload is a UTF-8 text segment.
//
// The helper does not print anything on success. On errors it writes a line
// to stderr and exits with a non-zero status.

const { Gio, GLib } = imports.gi;

const BUS_NAME = 'org.freedesktop.portal.Desktop';
const BUS_PATH = '/org/freedesktop/portal/desktop';
const IFACE = 'org.freedesktop.portal.RemoteDesktop';

// RemoteDeviceType keyboard.
const DEVICE_KEYBOARD = 1;
// Minimum printable code point; everything below (except newline and tab)
// is dropped.
const MIN_PRINTABLE = 0x20;
const CHAR_TAB = 9;
const CHAR_NEWLINE = 10;
const CHAR_CARRIAGE_RETURN = 13;
// Special keysyms that do not follow the Unicode offset rule.
const KEYSYM_TAB = 0xff89;
const KEYSYM_RETURN = 0xff0d;
// Unicode keysym offset (XKB: code points above 0xff).
const UNICODE_KEYSYM_OFFSET = 0x01000000;
// Empty options dictionary.
const EMPTY_OPTIONS = new GLib.Variant('a{sv}', {});

// Minimum delay between two key events, in milliseconds.
const INTER_KEY_INTERVAL_MS = 3;

function errorExit(message, cause) {
    if (cause !== undefined && cause !== null && cause.message) {
        log(`sluhach: ${message}: ${cause.message}`);
    } else {
        log(`sluhach: ${message}`);
    }
    GLib.exit(1);
}

function newStringVariant(value) {
    return new GLib.Variant('s', value);
}

function newUint32Variant(value) {
    return new GLib.Variant('u', value);
}

function makeProxy() {
    return Gio.DBusProxy.new_for_bus_sync(
        Gio.BusType.SESSION,
        Gio.DBusProxyFlags.NONE,
        null,
        BUS_NAME,
        BUS_PATH,
        IFACE,
        null);
}

function callVoid(proxy, method, variant) {
    proxy.call(
        method,
        Gio.DBusCallFlags.NONE,
        -1,
        variant,
        null);
    variant.run_dispose();
}

function keysymsForText(text) {
    const keysyms = [];
    for (const ch of text) {
        const cp = ch.codePointAt(0);
        if (cp === CHAR_TAB) {
            keysyms.push(KEYSYM_TAB);
        } else if (cp === CHAR_NEWLINE || cp === CHAR_CARRIAGE_RETURN) {
            keysyms.push(KEYSYM_RETURN);
        } else if (cp >= MIN_PRINTABLE && cp !== 0x7f) {
            keysyms.push(cp <= 0xff ? cp : UNICODE_KEYSYM_OFFSET + cp);
        }
    }
    return keysyms;
}

function main() {
    let proxy;
    try {
        proxy = makeProxy();
    } catch (e) {
        errorExit('cannot connect to xdg-desktop-portal', e);
    }

    let handle = '';
    try {
        const reply = proxy.call(
            'org.freedesktop.portal.Session.CreateSession',
            Gio.DBusCallFlags.NONE,
            -1,
            new GLib.Variant('(sa{sv})', ['', EMPTY_OPTIONS]),
            null);
        handle = reply.get_child_value(0).get_string()[0];
        reply.run_dispose();
    } catch (e) {
        errorExit('cannot create portal session', e);
    }

    try {
        callVoid(
            proxy,
            'org.freedesktop.portal.Session.SelectDevices',
            new GLib.Variant('(sua{sv})', [
                handle,
                0,
                new GLib.Variant('a{sv}', {
                    types: newUint32Variant(DEVICE_KEYBOARD),
                }),
            ]));
    } catch (e) {
        errorExit('cannot select keyboard device', e);
    }

    try {
        callVoid(
            proxy,
            'org.freedesktop.portal.Session.Start',
            new GLib.Variant('(sa{sv})', ['', EMPTY_OPTIONS]));
    } catch (e) {
        errorExit('cannot start portal session', e);
    }

    const stdin = new Gio.DataInputStream({
        base_stream: new Gio.UnixInputStream({ fd: 0, close_fd: false }),
    });

    while (true) {
        const line = stdin.read_line_utf8(null);
        const text = line[0];
        if (text === null) {
            break;
        }

        const trimmed = text.trim();
        if (trimmed === '') {
            continue;
        }
        if (!trimmed.startsWith('t ')) {
            log('sluhach: skipping malformed protocol line');
            continue;
        }

        const payload = trimmed.substring(2).trim();
        let decoded;
        try {
            decoded = GLib.base64_decode(payload);
        } catch (e) {
            log('sluhach: cannot decode segment');
            continue;
        }

        const [valid, segment] = GLib.utf8_validate(decoded, -1);
        if (!valid) {
            log('sluhach: segment is not valid utf-8');
            continue;
        }

        try {
            for (const keysym of keysymsForText(segment)) {
                callVoid(
                    proxy,
                    'org.freedesktop.portal.Session.NotifyKeyboardKeysym',
                    new GLib.Variant('(suu)', [handle, 0, keysym]));
                GLib.usleep(INTER_KEY_INTERVAL_MS * 1000);
            }
        } catch (e) {
            errorExit('cannot type segment', e);
        }
    }

    GLib.exit(0);
}

main();
