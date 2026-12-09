#!/usr/bin/env python3
"""Extract "METHOD /path" lines from an openapi-typescript generated types file.

Usage: extract_openapi_routes.py <driveTypes.ts> > routes.txt

The input is the generated API description that ships with the open-source
Drive SDK (client/js/src/internal/apiService/driveTypes.ts). Only the route
list (method and path) is extracted.
"""
import re
import sys

path = None
in_paths = False
for line in open(sys.argv[1], encoding="utf-8"):
    if line.startswith("export interface paths {"):
        in_paths = True
        continue
    if in_paths and line.startswith("}"):
        break
    if not in_paths:
        continue
    m = re.match(r'^    "(/[^"]+)": \{', line)
    if m:
        path = m.group(1)
        continue
    m = re.match(r"^        (get|put|post|delete|patch): ", line)
    if m and path:
        print(f"{m.group(1).upper()} {path}")
