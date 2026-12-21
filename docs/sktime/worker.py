"""Small, local-only sktime forecasting worker for ThingsPanel."""
import json
import math
import os
import socketserver
from pathlib import Path

import pandas as pd
from sktime.forecasting.naive import NaiveForecaster


def predict(samples):
    if not isinstance(samples, list) or not 3 <= len(samples) <= 100:
        raise ValueError("bad window")
    if not all(type(x) in (int, float) and math.isfinite(x) for x in samples):
        raise ValueError("bad sample")
    model = NaiveForecaster(strategy="drift")
    model.fit(pd.Series(samples, dtype=float))
    return float(model.predict(fh=[1]).iloc[0])


class Handler(socketserver.StreamRequestHandler):
    timeout = 0.2

    def handle(self):
        try:
            data = json.loads(self.rfile.readline(4096))
            value = predict(data["samples"])
            self.wfile.write(json.dumps({"value": value}, allow_nan=False).encode() + b"\n")
        except (ValueError, KeyError, TypeError, OverflowError, OSError):
            return


if __name__ == "__main__":
    path = Path(os.environ["TP_SKTIME_SOCKET"])
    if not path.is_absolute():
        raise ValueError("Use an absolute socket path")
    os.umask(0o077)
    predict([10, 12, 14])  # Warm imports before accepting requests.
    with socketserver.UnixStreamServer(str(path), Handler) as server:
        try:
            server.serve_forever()
        finally:
            path.unlink(missing_ok=True)
