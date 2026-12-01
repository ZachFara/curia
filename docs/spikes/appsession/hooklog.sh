#!/bin/sh
# logs each hook payload: one JSON line per event into hooks.log next to this script
d=$(dirname "$0"); cat | tr -d '\n' >> "$d/hooks.log"; echo >> "$d/hooks.log"
