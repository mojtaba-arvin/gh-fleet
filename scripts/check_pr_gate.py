#!/usr/bin/env python3
"""Fail the aggregate PR gate unless every required job completed successfully."""
from __future__ import annotations
import os
import sys

REQUIRED_RESULTS = ("BUILD_RESULT", "ATTRIBUTION_RESULT", "MESSAGE_RESULT")

def gate_errors(results: dict[str, str]) -> list[str]:
    errors = []
    for key in REQUIRED_RESULTS:
        value = results.get(key)
        if value != "success":
            errors.append(f"{key} must be success (received {value or 'missing'})")
    return errors

def main() -> int:
    results = {key: os.environ.get(key, "") for key in REQUIRED_RESULTS}
    errors = gate_errors(results)
    if errors:
        for error in errors:
            print(f"ERROR: {error}", file=sys.stderr)
        return 1
    print("all required PR checks succeeded")
    return 0

if __name__ == "__main__":
    raise SystemExit(main())
