"""Origin startup hook. Keep Origin calls on its message-loop thread."""


def _origin_relay_start():
    import ctypes
    import os
    import socket
    import subprocess
    import sys
    import time
    from contextlib import ExitStack
    from pathlib import Path

    root = Path(__file__).resolve().parent
    if getattr(sys, "_origin_relay_timer", None) or os.environ.get("ORIGIN_MCP_DISABLE_AUTOSTART"):
        return
    command = ctypes.windll.kernel32.GetCommandLineW
    command.restype = ctypes.c_wchar_p
    args = command().lower().split()
    if any(arg in args for arg in ("-rs", "-embedding", "/embedding", "-automation", "/automation")):
        return
    # Isolated launches must never attach their Bridge to the desktop daemon.
    port = int(os.environ.get("ORIGIN_MCP_AUTOSTART_PORT", "8765"))
    if os.environ.get("ORIGIN_MCP_BRIDGE_HANDSHAKE") and port == 8765:
        return
    if not 1 <= port <= 65535:
        return

    def log(message):
        try:
            with (root / "startup.log").open("a", encoding="utf-8") as stream:
                print(time.strftime("%Y-%m-%d %H:%M:%S"), os.getpid(), message, file=stream)
        except OSError:
            pass

    stopped = False
    check_at = 0
    failures = 0

    def monitor():
        nonlocal check_at, failures
        if time.monotonic() < check_at:
            return
        check_at = time.monotonic() + 10
        # A local bind is immediate, even when no service is running. Leave
        # occupied ports alone. Concurrent starters arbitrate via net.Listen.
        try:
            with socket.socket(socket.AF_INET, socket.SOCK_STREAM) as probe:
                probe.bind(("127.0.0.1", port))
        except OSError:
            failures = 0
            return
        failures += 1
        check_at = time.monotonic() + min(120, 10 * (2 ** min(4, failures - 1)))
        try:
            proc = subprocess.Popen(
                [str(root / "origin-mcp.exe"), "daemon", "--listen", f"127.0.0.1:{port}"], cwd=root,
                stdin=subprocess.DEVNULL, stdout=subprocess.DEVNULL,
                stderr=subprocess.DEVNULL, creationflags=subprocess.CREATE_NO_WINDOW,
            )
            log(f"started daemon {proc.pid}")
        except OSError as error:
            log(f"daemon start failed: {error}")

    active = None
    resources = ExitStack()
    busy = False
    retry_at = 0
    user32 = ctypes.WinDLL("user32", use_last_error=True)
    timer_proc = ctypes.WINFUNCTYPE(None, ctypes.c_void_p, ctypes.c_uint, ctypes.c_size_t, ctypes.c_ulong)
    user32.SetTimer.argtypes = [ctypes.c_void_p, ctypes.c_size_t, ctypes.c_uint, timer_proc]
    user32.SetTimer.restype = ctypes.c_size_t
    user32.KillTimer.argtypes = [ctypes.c_void_p, ctypes.c_size_t]

    def connect():
        import originpro
        if originpro.oext or originpro.lt_float("@V") < 9.8:
            raise RuntimeError("Origin in-process API required")
        sys.path.insert(0, str(root))
        try:
            from operations import Operations
            from server import Bridge, handshake_path
        finally:
            sys.path.pop(0)
        bridge = Bridge(Operations(originpro), handshake_path())
        try:
            resources.enter_context(bridge.listening())
        except PermissionError:
            # Another Origin window owns the exclusive lock. Wait for its exit.
            return None
        bridge.origin.initialize_native_origin()
        monitor()
        log("bridge ready")
        return bridge

    def close():
        nonlocal stopped
        stopped = True
        user32.KillTimer(None, timer)
        resources.close()
        sys._origin_relay_timer = None

    @timer_proc
    def tick(hwnd, msg, event, now):
        nonlocal busy, active, retry_at, resources
        if busy or stopped:
            return
        busy = True
        try:
            if active is None:
                if time.monotonic() >= retry_at:
                    retry_at = time.monotonic() + 5
                    active = connect()
            else:
                monitor()
                active.poll()
                if active.stopping:
                    close()
        except OSError as exc:
            log(f"bridge I/O error: {exc}")
            resources.close()
            resources = ExitStack()
            active = None
            retry_at = time.monotonic() + 5
        except Exception as exc:
            log(f"bridge failed: {type(exc).__name__}: {exc}")
            close()
        finally:
            busy = False

    timer = user32.SetTimer(None, 0, 50, tick)
    if not timer:
        log("SetTimer failed")
        return
    # Keep callback objects alive, including after KillTimer for queued WM_TIMERs.
    sys._origin_relay_timer = (tick, close)
    import atexit
    atexit.register(lambda: None if stopped else close())


_origin_relay_start()
