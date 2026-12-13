"""Start the v2 bridge from Origin's embedded Python on the UI thread."""

import sys
from pathlib import Path


def main():
    if sys.platform != "win32" or Path(sys.executable).name.lower() != "origin64.exe":
        raise RuntimeError("Run the bridge from OriginPro using LabTalk run -pyf.")
    if sys.version_info < (3, 10):
        raise RuntimeError("The v2 bridge requires OriginPro's embedded Python 3.10 or newer.")
    sys.path.insert(0, str(Path(__file__).resolve().parent))
    previous = sys.dont_write_bytecode
    try:
        sys.dont_write_bytecode = True
        from operations import Operations
        from server import Bridge, handshake_path
    finally:
        sys.dont_write_bytecode = previous

    import originpro

    if originpro.oext or originpro.lt_float("@V") < 9.8:
        raise RuntimeError("The v2 bridge requires OriginPro's in-process Python API (Origin 9.8+).")
    operations = Operations(originpro)
    operations.initialize_native_origin()
    Bridge(operations, handshake_path()).serve()


if __name__ == "__main__":
    main()
