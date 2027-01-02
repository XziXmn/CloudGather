#!/bin/sh
set -eu

PUID="${PUID:-1000}"
PGID="${PGID:-1000}"
DATA_DIR="${CIRRO_DATA:-/data}"

# Strict positive integer validation for UID/GID (reject 0 and non-numeric usernames).
case "$PUID" in
  ''|0*|*[!0-9]*)
    echo "ERROR: PUID must be a positive integer (>=1), got: $PUID" >&2
    exit 1
    ;;
esac
case "$PGID" in
  ''|0*|*[!0-9]*)
    echo "ERROR: PGID must be a positive integer (>=1), got: $PGID" >&2
    exit 1
    ;;
esac

# Drop privileges after ensuring ONLY /data (or its real subdirectories) is writable by target UID:GID.
# Never recursively chown external media mounts (e.g. /, /media, /strm) or cross nested mounts/symlinks.
if [ "$(id -u)" = "0" ]; then
  # Validate whitelist and reject parent-traversal segments BEFORE mkdir -p.
  case "$DATA_DIR" in
    */../*|*/..|../*|..)
      echo "ERROR: refusing CIRRO_DATA containing parent traversal: $DATA_DIR" >&2
      exit 1
      ;;
    /data|/data/*)
      ;;
    *)
      echo "ERROR: refusing to create or chown CIRRO_DATA outside /data whitelist: $DATA_DIR" >&2
      exit 1
      ;;
  esac
  mkdir -p "$DATA_DIR"
  REAL_DATA="$(readlink -f "$DATA_DIR" 2>/dev/null || echo '')"
  case "$REAL_DATA" in
    /data|/data/*)
      ;;
    *)
      echo "ERROR: refusing to chown CIRRO_DATA outside /data whitelist (resolved: $REAL_DATA)" >&2
      exit 1
      ;;
  esac
  # BusyBox-compatible POSIX check (avoid GNU-only find -quit).
  if [ -n "$(find "$REAL_DATA" -xdev ! -type l \( ! -user "$PUID" -o ! -group "$PGID" \) -print 2>/dev/null | head -n 1)" ]; then
    find "$REAL_DATA" -xdev ! -type l \( ! -user "$PUID" -o ! -group "$PGID" \) -exec chown -h "${PUID}:${PGID}" {} +
  fi
  exec su-exec "${PUID}:${PGID}" /usr/local/bin/cirro "$@"
fi

exec /usr/local/bin/cirro "$@"
