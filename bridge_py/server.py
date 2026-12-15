from __future__ import annotations

import ctypes
import hashlib
import hmac
import json
import math
import os
import secrets
import socket
import time
import uuid
from collections import OrderedDict, deque
from contextlib import contextmanager
from ctypes import wintypes
from dataclasses import dataclass, field
from datetime import datetime, timedelta, timezone
from pathlib import Path

MAX_FRAME = 1 << 20
LEASE_SECONDS = 60
RENEW_SECONDS = 10
CONTROL = {"ping", "task_status", "cancel_task", "shutdown"}


class BridgeError(Exception):
    def __init__(self, code, message, *next_actions):
        super().__init__(message)
        self.code = code
        self.next_actions = next_actions

    def as_dict(self):
        return {
            "code": self.code,
            "message": str(self),
            "recoverable": bool(self.next_actions),
            "next_actions": list(self.next_actions),
        }


def handshake_path():
    override = os.environ.get("ORIGIN_MCP_BRIDGE_HANDSHAKE")
    path = Path(override) if override else Path(os.environ["LOCALAPPDATA"]) / "origin-mcp" / "bridge.json"
    if not path.is_absolute():
        raise ValueError("Bridge handshake path must be absolute.")
    return path


def encode(value):
    return json.dumps(value, ensure_ascii=False, allow_nan=False, separators=(",", ":")).encode("utf-8")


def object_from_pairs(pairs):
    result = {}
    for key, value in pairs:
        if key in result:
            raise ValueError("Duplicate JSON key.")
        result[key] = value
    return result


def finite_float(text):
    number = float(text)
    if not math.isfinite(number):
        raise ValueError("Non-finite JSON number.")
    return number


def pump_windows_messages():
    user32 = ctypes.windll.user32
    message = wintypes.MSG()
    for _ in range(64):
        if not user32.PeekMessageW(ctypes.byref(message), None, 0, 0, 1):
            break
        user32.TranslateMessage(ctypes.byref(message))
        user32.DispatchMessageW(ctypes.byref(message))


def write_private_file(path, content):
    import msvcrt

    class SecurityAttributes(ctypes.Structure):
        _fields_ = [("length", wintypes.DWORD), ("descriptor", ctypes.c_void_p),
                    ("inherit_handle", wintypes.BOOL)]

    kernel = ctypes.WinDLL("kernel32", use_last_error=True)
    security = ctypes.WinDLL("advapi32", use_last_error=True)
    convert = security.ConvertStringSecurityDescriptorToSecurityDescriptorW
    convert.argtypes = [wintypes.LPCWSTR, wintypes.DWORD, ctypes.POINTER(ctypes.c_void_p),
                        ctypes.POINTER(wintypes.DWORD)]
    convert.restype = wintypes.BOOL
    create = kernel.CreateFileW
    create.argtypes = [wintypes.LPCWSTR, wintypes.DWORD, wintypes.DWORD,
                       ctypes.POINTER(SecurityAttributes), wintypes.DWORD, wintypes.DWORD, wintypes.HANDLE]
    create.restype = wintypes.HANDLE
    kernel.CloseHandle.argtypes = [wintypes.HANDLE]
    kernel.LocalFree.argtypes = [ctypes.c_void_p]
    kernel.LocalFree.restype = ctypes.c_void_p

    descriptor = ctypes.c_void_p()
    # Protect the credential file from inherited grants; OW is the file owner.
    if not convert("D:P(A;;FA;;;OW)", 1, ctypes.byref(descriptor), None):
        raise ctypes.WinError(ctypes.get_last_error())
    try:
        attributes = SecurityAttributes(ctypes.sizeof(SecurityAttributes), descriptor, False)
        handle = create(str(path), 0x40000000, 0, ctypes.byref(attributes), 1, 0x80, None)
        if handle == ctypes.c_void_p(-1).value:
            raise ctypes.WinError(ctypes.get_last_error())
    finally:
        kernel.LocalFree(descriptor)
    try:
        fd = msvcrt.open_osfhandle(handle, os.O_WRONLY | os.O_BINARY)
    except OSError:
        kernel.CloseHandle(handle)
        raise
    with os.fdopen(fd, "wb") as output:
        output.write(content)


def read_request(connection):
    frame = bytearray()
    until = time.monotonic() + 0.2
    while len(frame) < MAX_FRAME:
        left = until - time.monotonic()
        if left <= 0:
            raise TimeoutError("Request frame deadline exceeded.")
        connection.settimeout(left)
        part = connection.recv(min(65536, MAX_FRAME - len(frame)))
        if not part:
            raise ValueError("Incomplete request frame.")
        frame.extend(part)
        if b"\n" in part:
            if frame.count(b"\n") != 1 or not frame.endswith(b"\n"):
                raise ValueError("Expected one JSON frame per connection.")
            return json.loads(
                frame.decode("utf-8"), object_pairs_hook=object_from_pairs,
                parse_float=finite_float, parse_constant=finite_float,
            )
    raise ValueError("Request frame exceeds the size limit.")


class Replay:
    def __init__(self, capacity=65536, result_budget=8 * MAX_FRAME):
        self.capacity = capacity
        self.result_budget = result_budget
        self.fingerprints = {}
        self.results = OrderedDict()
        self.executing = set()
        self.result_bytes = 0

    def begin(self, request_id, fingerprint):
        if request_id in self.fingerprints:
            if fingerprint != self.fingerprints[request_id]:
                raise BridgeError("request_id_conflict", "This ID was used for a different request.")
            if request_id in self.results:
                return self.results[request_id]
            if request_id in self.executing:
                raise BridgeError("busy", "The request is still executing.", "retry with the same ID")
            raise BridgeError("replay_unavailable", "The request result was evicted.", "inspect Origin state")
        if len(self.fingerprints) >= self.capacity:
            raise BridgeError("busy", "The bridge replay ledger is full.", "restart the bridge when idle")
        self.fingerprints[request_id] = fingerprint
        self.executing.add(request_id)
        return None

    def finish(self, request_id, frame):
        self.executing.remove(request_id)
        self.results[request_id] = frame
        self.result_bytes += len(frame)
        while self.result_bytes > self.result_budget:
            _, evicted = self.results.popitem(last=False)
            self.result_bytes -= len(evicted)


@dataclass
class Task:
    steps: list
    capture_state: bool = False
    ready_at: float = field(default_factory=lambda: time.monotonic() + 0.1)
    state: str = "queued"
    result: dict | None = None
    error: dict | None = None
    cancel_requested: bool = False


class Bridge:
    def __init__(self, origin, path):
        self.origin = origin
        self.path = path
        self.token = secrets.token_urlsafe(32)
        self.generation = secrets.token_urlsafe(16)
        self.lease_id = secrets.token_urlsafe(16)
        self.replay = Replay()
        self.tasks = {}
        self.pending = deque()
        self.stopping = False

    @contextmanager
    def listening(self):
        import msvcrt

        self.path.parent.mkdir(parents=True, exist_ok=True)
        lock_path = self.path.with_name(self.path.name + ".lock")
        with lock_path.open("a+b") as lock:
            msvcrt.locking(lock.fileno(), msvcrt.LK_NBLCK, 1)
            with socket.socket(socket.AF_INET, socket.SOCK_STREAM) as listener:
                self.listener = listener
                listener.setsockopt(socket.SOL_SOCKET, socket.SO_EXCLUSIVEADDRUSE, 1)
                listener.bind(("127.0.0.1", 0))
                listener.listen(16)
                listener.setblocking(False)
                try:
                    self.publish()
                    yield
                finally:
                    self.clear_lease()

    def poll(self):
        self.renew()
        self.accept_one()
        if self.pending and not self.stopping:
            task_id = self.pending[0]
            if time.monotonic() >= self.tasks[task_id].ready_at:
                self.pending.popleft()
                self.run_task(task_id)

    def publish(self):
        now = datetime.now(timezone.utc)
        payload = {
            "handshake_version": 2,
            "protocol_version": 2,
            "host": "127.0.0.1",
            "port": self.listener.getsockname()[1],
            "token": self.token,
            "origin_pid": os.getpid(),
            "generation": self.generation,
            "lease_id": self.lease_id,
            "updated_at": now.isoformat(),
            "expires_at": (now + timedelta(seconds=LEASE_SECONDS)).isoformat(),
        }
        temporary = self.path.with_name(f"{self.path.name}.{uuid.uuid4().hex}.tmp")
        try:
            write_private_file(temporary, encode(payload) + b"\n")
            os.replace(temporary, self.path)
        finally:
            temporary.unlink(missing_ok=True)
        tick = time.monotonic()
        self.renew_at = tick + RENEW_SECONDS
        self.published_at = now.timestamp()
        self.expires_at = tick + LEASE_SECONDS

    def renew(self):
        # Monotonic time may pause during sleep. Renew promptly on a clock jump.
        elapsed = time.time() - self.published_at
        if time.monotonic() >= self.renew_at or elapsed > 20 or elapsed < -3:
            try:
                self.publish()
            except PermissionError:
                # Windows may deny replacement while a reader holds the old file.
                self.published_at = time.time()
                self.renew_at = time.monotonic() + 0.2

    def clear_lease(self):
        try:
            current = json.loads(self.path.read_bytes())
            if current.get("generation") == self.generation:
                self.path.unlink(missing_ok=True)
        except (OSError, ValueError, AttributeError):
            pass

    def accept_one(self, control_only=False):
        try:
            connection, _ = self.listener.accept()
        except (TimeoutError, BlockingIOError):
            return False
        with connection:
            try:
                frame = self.handle(read_request(connection), control_only)
            except (ValueError, RecursionError):
                frame = self.response(None, error=BridgeError("invalid_request", "Malformed JSON frame."))
            except OSError:
                return True
            try:
                connection.settimeout(0.2)
                connection.sendall(frame)
            except OSError:
                pass
        return True

    def response(self, request_id, *, result=None, error=None, authenticated=False):
        payload = {"v": 2, "id": request_id, "ok": error is None}
        if authenticated:
            payload.update(generation=self.generation, lease_id=self.lease_id)
        if error:
            payload["error"] = error.as_dict()
        else:
            payload["result"] = result
        frame = encode(payload) + b"\n"
        if len(frame) > MAX_FRAME:
            return self.response(request_id, authenticated=authenticated, error=BridgeError(
                "response_too_large", "Response exceeds the frame limit.", "request a bounded slice",
            ))
        return frame

    def handle(self, request, control_only=False):
        request_id = request.get("id") if isinstance(request, dict) else None
        if not isinstance(request_id, str) or not request_id.isascii() or not 0 < len(request_id) <= 128:
            return self.response(None, error=BridgeError("invalid_request", "Invalid request ID."))
        authenticated = False
        try:
            token = request.get("token")
            if not isinstance(token, str) or not token.isascii() or not hmac.compare_digest(token, self.token):
                raise BridgeError("unauthorized", "The bridge token did not match.")
            authenticated = True
            if request.get("v") != 2 or type(request.get("v")) is not int:
                raise BridgeError("invalid_request", "Expected protocol version 2.")
            if request.get("generation") != self.generation or request.get("lease_id") != self.lease_id:
                raise BridgeError("generation_mismatch", "The request belongs to a different lease.")
            if time.monotonic() >= self.expires_at:
                raise BridgeError("lease_expired", "The bridge lease expired.")
            method, params = request.get("method"), request.get("params")
            if not isinstance(method, str) or not method or not isinstance(params, dict):
                raise BridgeError("invalid_request", "Expected a method and a parameters object.")
            if control_only and method not in CONTROL:
                raise BridgeError("busy", "An Origin batch is running.", "retry with the same ID")
            canonical = json.dumps([method, params], sort_keys=True, ensure_ascii=True, separators=(",", ":"))
            fingerprint = hashlib.sha256(canonical.encode("ascii")).digest()
            cached = self.replay.begin(request_id, fingerprint)
            if cached is not None:
                return cached
        except BridgeError as exc:
            return self.response(request_id, error=exc, authenticated=authenticated)
        try:
            result = self.dispatch(method, params)
            frame = self.response(request_id, result=result, authenticated=True)
        except BridgeError as exc:
            frame = self.response(request_id, error=exc, authenticated=True)
        except Exception as exc:
            frame = self.response(request_id, authenticated=True, error=BridgeError(
                "origin_operation_failed", f"Origin operation failed ({type(exc).__name__}).",
            ))
        self.replay.finish(request_id, frame)
        return frame

    def dispatch(self, method, params):
        if method == "ping":
            return self.origin.runtime()
        if method == "shutdown":
            self.stopping = True
            return {"stopping": True}
        if method == "batch_exec":
            capture = params.get("capture_state", False)
            if type(capture) is not bool:
                raise BridgeError("invalid_request", "capture_state must be a boolean.")
            steps = self.origin.batch_steps(params)
            if not capture:
                return self.run_batch(steps)
            before = self.capture_state()
            result = self.run_batch(steps, result_budget=MAX_FRAME - 640_000)
            result["before"] = before
            result["after"] = self.capture_state()
            return result
        if method == "submit_task":
            target, arguments = params.get("method"), params.get("params")
            capture = params.get("capture_state", False)
            if not isinstance(target, str) or not isinstance(arguments, dict) or type(capture) is not bool:
                raise BridgeError("invalid_request", "Expected an async method and its parameters.")
            steps = self.origin.batch_steps(arguments if target == "batch_exec" else {
                "steps": [{"step_id": "task", "method": target, "params": arguments}],
            })
            if len(self.tasks) >= 128:
                done = next((key for key, task in self.tasks.items() if task.state in {"completed", "failed", "cancelled"}), None)
                if done is None:
                    raise BridgeError("busy", "The task queue is full.", "poll existing tasks")
                del self.tasks[done]
            task_id = uuid.uuid4().hex
            self.tasks[task_id] = Task(steps, capture_state=capture)
            self.pending.append(task_id)
            return {"task_id": task_id, "state": "queued"}
        if method in {"task_status", "cancel_task"}:
            task_id = params.get("task_id")
            task = self.tasks.get(task_id) if isinstance(task_id, str) else None
            if task is None:
                raise BridgeError("task_not_found", "This task is not available in the current generation.")
            if method == "cancel_task" and task.state in {"queued", "running"}:
                task.cancel_requested = True
                if task.state == "queued":
                    self.pending.remove(task_id)
                    task.state = "cancelled"
            return {
                "task_id": task_id, "state": task.state, "cancel_requested": task.cancel_requested,
                **({"result": task.result} if task.result is not None else {}),
                **({"error": task.error} if task.error is not None else {}),
            }
        return self.origin.invoke(method, params)

    def capture_state(self):
        snapshot = self.origin.snapshot({"scope": "project"})
        while len(encode(snapshot)) > 300_000:
            snapshot["windows"] = snapshot["windows"][:len(snapshot["windows"]) // 2]
            snapshot["truncated"] = True
        return snapshot

    def run_batch(self, steps, task=None, result_budget=MAX_FRAME - 4096):
        completed = []
        total_bytes = 0
        for index, step in enumerate(steps):
            if task is not None:
                self.accept_one(control_only=True)
                if task.cancel_requested or self.stopping:
                    return {"status": "cancelled", "completed_steps": completed}
            self.renew()
            try:
                params = self.origin.resolve(step["params"], completed)
                value = self.origin.invoke(step["method"], params)
                item = {"step_id": step["step_id"], "result": value}
                total_bytes += len(encode(item)) + 1
                if total_bytes > result_budget:
                    raise BridgeError(
                        "response_too_large", "Batch results exceed the frame budget.",
                        "inspect Origin state or request a bounded slice",
                    )
            except Exception as exc:
                failure = exc if isinstance(exc, BridgeError) else BridgeError(
                    "origin_operation_failed", f"Origin step failed ({type(exc).__name__}).",
                )
                return {
                    "status": "failed", "failed_index": index,
                    "completed_steps": completed, "step_error": failure.as_dict(),
                }
            completed.append(item)
            pump_windows_messages()
        return {"status": "completed", "completed_steps": completed}

    def run_task(self, task_id):
        task = self.tasks[task_id]
        task.state = "running"
        try:
            if task.capture_state:
                before = self.capture_state()
                task.result = self.run_batch(task.steps, task, result_budget=MAX_FRAME - 640_000)
                task.result["before"] = before
                task.result["after"] = self.capture_state()
            else:
                task.result = self.run_batch(task.steps, task)
        except Exception as exc:
            task.state = "failed"
            task.error = BridgeError("origin_operation_failed", f"Origin task failed ({type(exc).__name__}).").as_dict()
        else:
            task.state = task.result["status"]
            task.error = task.result.get("step_error")
