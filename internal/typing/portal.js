// sluhach live dictation helper.
//
// Reads recognized text segments from stdin and pastes them into the focused
// window through the xdg-desktop-portal RemoteDesktop interface. Every stdin
// line is "t <base64>", where the payload is a UTF-8 text segment. Errors are
// written to stderr and terminate the helper with a non-zero status.

const { Gio, GioUnix, GLib } = imports.gi;
const System = imports.system;

const PORTAL_BUS = 'org.freedesktop.portal.Desktop';
const PORTAL_PATH = '/org/freedesktop/portal/desktop';
const REMOTE_DESKTOP = 'org.freedesktop.portal.RemoteDesktop';
const REQUEST = 'org.freedesktop.portal.Request';
const SESSION = 'org.freedesktop.portal.Session';

const KEYBOARD_DEVICE = 1;
const KEY_PRESSED = 1;
const KEY_RELEASED = 0;
const KEY_LEFTCTRL = 29;
const KEY_LEFTSHIFT = 42;
const KEY_V = 47;
const KEY_INTERVAL_US = 3000;
const PASTE_DELAY_US = 20000;
// RESTORE_DELAY_US gives the focused application time to request the pasted
// clipboard contents before the previous contents are restored.
const RESTORE_DELAY_US = 100000;
const REQUEST_TIMEOUT_MS = 30000;
const PRESERVE_CLIPBOARD_ARG = 'preserve-clipboard';

// RemoteDesktop session persistence. The token is single-use; a fresh token
// is returned by Start and written back immediately.
const PERSIST_MODE = 2;
const TOKEN_PATH = GLib.build_filenamev([
    GLib.get_user_cache_dir(),
    'sluhach',
    'portal-restore-token',
]);

function fail(message, err) {
    log(err && err.message ? `sluhach: ${message}: ${err.message}` : `sluhach: ${message}`);
    System.exit(1);
}

function stringFromVariant(variant) {
    if (!variant) {
        return '';
    }
    if (variant.get_type_string() === 'v') {
        variant = variant.get_variant();
    }
    return variant.get_type_string() === 's' ? variant.get_string()[0] : '';
}

function readToken() {
    try {
        const [ok, contents] = GLib.file_get_contents(TOKEN_PATH);
        if (ok) {
            return new TextDecoder('utf-8', { fatal: true })
                .decode(contents)
                .trim();
        }
    } catch (err) {
        // No saved token yet; the portal will show its permission dialog.
    }
    return '';
}

function saveToken(token) {
    if (!token) {
        return;
    }
    try {
        GLib.mkdir_with_parents(GLib.path_get_dirname(TOKEN_PATH), 0o700);
        GLib.file_set_contents(TOKEN_PATH, token);
    } catch (err) {
        log(`sluhach: cannot save portal token: ${err.message}`);
    }
}

function decodeBytes(bytes) {
    if (!bytes || bytes.length === 0) {
        return '';
    }
    return new TextDecoder('utf-8', { fatal: true }).decode(bytes.get_data());
}

function copyBytesToClipboard(data, type) {
    const args = ['wl-copy'];
    if (type) {
        args.push('-t', type);
    }
    // wl-copy forks a background process that may inherit stderr, so avoid
    // STDERR_PIPE: communicate() would wait for the forked owner to exit.
    const proc = Gio.Subprocess.new(
        args,
        Gio.SubprocessFlags.STDIN_PIPE |
        Gio.SubprocessFlags.STDOUT_SILENCE |
        Gio.SubprocessFlags.STDERR_SILENCE);
    const [ok] = proc.communicate(new GLib.Bytes(data), null);
    if (!ok) {
        throw new Error('wl-copy failed');
    }
}

function copyToClipboard(text) {
    copyBytesToClipboard(new TextEncoder().encode(text), '');
}

// chooseClipboardType prefers plain UTF-8 text when the clipboard offers it,
// otherwise returns the first advertised MIME type.
function chooseClipboardType(types) {
    for (const preferred of ['text/plain;charset=utf-8', 'UTF8_STRING', 'text/plain']) {
        if (types.includes(preferred)) {
            return preferred;
        }
    }
    return types.length > 0 ? types[0] : '';
}

// isPlainTextType reports whether type is a standard plain-text MIME type.
function isPlainTextType(type) {
    return type === 'text/plain;charset=utf-8' ||
        type === 'UTF8_STRING' ||
        type === 'STRING' ||
        type === 'TEXT' ||
        type === 'text/plain';
}

// readClipboard snapshots the current Wayland clipboard. It returns null when
// no clipboard selection exists.
function readClipboard() {
    const probe = Gio.Subprocess.new(
        ['wl-paste', '--list-types'],
        Gio.SubprocessFlags.STDOUT_PIPE |
        Gio.SubprocessFlags.STDERR_SILENCE);
    const [listed, typesOut] = probe.communicate(null, null);
    if (!listed) {
        return null;
    }
    let types;
    try {
        types = decodeBytes(typesOut)
            .split('\n')
            .map((value) => value.trim())
            .filter((value) => value !== '');
    } catch (err) {
        return null;
    }
    const type = chooseClipboardType(types);
    if (!type) {
        return null;
    }
    const args = ['wl-paste', '-t', type];
    if (isPlainTextType(type)) {
        args.push('--no-newline');
    }
    const reader = Gio.Subprocess.new(
        args,
        Gio.SubprocessFlags.STDOUT_PIPE |
        Gio.SubprocessFlags.STDERR_PIPE);
    const [read, stdout, stderr] = reader.communicate(null, null);
    if (!read) {
        throw new Error(`wl-paste failed: ${decodeBytes(stderr) || 'unknown error'}`);
    }
    return {
        type,
        data: stdout ? stdout.get_data() : new Uint8Array(0),
    };
}

function restoreClipboard(saved) {
    if (!saved) {
        const proc = Gio.Subprocess.new(
            ['wl-copy', '--clear'],
            Gio.SubprocessFlags.STDOUT_SILENCE |
            Gio.SubprocessFlags.STDERR_SILENCE);
        const [ok] = proc.communicate(null, null);
        if (!ok) {
            log('sluhach: cannot clear clipboard');
        }
        return;
    }
    try {
        copyBytesToClipboard(saved.data, saved.type);
    } catch (err) {
        log(`sluhach: cannot restore clipboard: ${err.message}`);
    }
}

function main() {
    let bus;
    try {
        bus = Gio.bus_get_sync(Gio.BusType.SESSION, null);
    } catch (err) {
        fail('cannot connect to xdg-desktop-portal', err);
    }

    const pending = new Map();
    bus.signal_subscribe(
        PORTAL_BUS,
        REQUEST,
        'Response',
        null,
        null,
        Gio.DBusSignalFlags.NONE,
        (_bus, _sender, path, _iface, _signal, params) => {
            const done = pending.get(path);
            if (!done) {
                return;
            }
            pending.delete(path);
            done(params.get_child_value(0).get_uint32(), params.get_child_value(1));
        });

    function call(method, params, replyType) {
        return bus.call_sync(
            PORTAL_BUS,
            PORTAL_PATH,
            REMOTE_DESKTOP,
            method,
            params,
            replyType,
            Gio.DBusCallFlags.NONE,
            -1,
            null);
    }

    function request(method, params) {
        const path = call(method, params, new GLib.VariantType('(o)')).get_child_value(0).get_string()[0];
        const loop = new GLib.MainLoop(null, false);
        let result = null;
        let failure = null;
        const timer = GLib.timeout_add(GLib.PRIORITY_DEFAULT, REQUEST_TIMEOUT_MS, () => {
            pending.delete(path);
            failure = new Error(`${method} timed out`);
            loop.quit();
            return GLib.SOURCE_REMOVE;
        });
        pending.set(path, (code, results) => {
            GLib.source_remove(timer);
            if (code === 0) {
                result = results;
            } else {
                failure = new Error(`${method} failed with response code ${code}`);
            }
            loop.quit();
        });
        loop.run();
        if (failure) {
            throw failure;
        }
        return result;
    }

    const token = `sluhach_${GLib.get_monotonic_time()}_${Math.floor(Math.random() * 1e9)}`;
    let session = '';
    try {
        const created = request('CreateSession', new GLib.Variant('(a{sv})', [{
            handle_token: GLib.Variant.new_string(`${token}_create`),
            session_handle_token: GLib.Variant.new_string(`${token}_session`),
        }]));
        session = stringFromVariant(created.lookup_value('session_handle', null));
        if (!session) {
            throw new Error('portal returned an empty session handle');
        }

        const selectOptions = {
            handle_token: GLib.Variant.new_string(`${token}_select`),
            types: GLib.Variant.new_uint32(KEYBOARD_DEVICE),
            persist_mode: GLib.Variant.new_uint32(PERSIST_MODE),
        };
        const restoreToken = readToken();
        if (restoreToken) {
            selectOptions.restore_token = GLib.Variant.new_string(restoreToken);
        }
        request('SelectDevices', new GLib.Variant('(oa{sv})', [session, selectOptions]));
        const started = request('Start', new GLib.Variant('(osa{sv})', [session, '', {
            handle_token: GLib.Variant.new_string(`${token}_start`),
        }]));
        saveToken(stringFromVariant(started.lookup_value('restore_token', null)));
    } catch (err) {
        fail('cannot start portal session', err);
    }

    function sendKeycode(keycode, state) {
        call('NotifyKeyboardKeycode',
            new GLib.Variant('(oa{sv}iu)', [session, {}, keycode, state]),
            null);
    }

    function paste() {
        sendKeycode(KEY_LEFTCTRL, KEY_PRESSED);
        sendKeycode(KEY_LEFTSHIFT, KEY_PRESSED);
        sendKeycode(KEY_V, KEY_PRESSED);
        sendKeycode(KEY_V, KEY_RELEASED);
        sendKeycode(KEY_LEFTSHIFT, KEY_RELEASED);
        sendKeycode(KEY_LEFTCTRL, KEY_RELEASED);
    }

    const preserveClipboard = ARGV.includes(PRESERVE_CLIPBOARD_ARG);
    const input = new Gio.DataInputStream({
        base_stream: new GioUnix.InputStream({ fd: 0, close_fd: false }),
    });
    while (true) {
        let line;
        try {
            line = input.read_line_utf8(null)[0];
        } catch (err) {
            fail('cannot read stdin', err);
        }
        if (line === null) {
            break;
        }
        const trimmed = line.trim();
        if (!trimmed) {
            continue;
        }
        if (!trimmed.startsWith('t ')) {
            log('sluhach: skipping malformed protocol line');
            continue;
        }
        let segment;
        try {
            segment = new TextDecoder('utf-8', { fatal: true }).decode(
                GLib.base64_decode(trimmed.slice(2).trim()));
        } catch (err) {
            log('sluhach: cannot decode segment');
            continue;
        }
        try {
            const saved = preserveClipboard ? readClipboard() : null;
            copyToClipboard(segment);
            GLib.usleep(PASTE_DELAY_US);
            paste();
            GLib.usleep(KEY_INTERVAL_US);
            if (preserveClipboard) {
                GLib.usleep(RESTORE_DELAY_US);
                restoreClipboard(saved);
            }
        } catch (err) {
            fail('cannot paste segment', err);
        }
    }

    try {
        bus.call_sync(
            PORTAL_BUS,
            session,
            SESSION,
            'Close',
            new GLib.Variant('()', []),
            null,
            Gio.DBusCallFlags.NONE,
            -1,
            null);
    } catch (err) {
        // Best-effort cleanup during shutdown.
    }
    System.exit(0);
}

main();
