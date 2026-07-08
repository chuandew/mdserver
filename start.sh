#!/usr/bin/env bash
set -e

SCRIPT_DIR="$(cd "$(dirname "$0")" && pwd)"
ROOT_DIR="$HOME/KnowledgeLibrary"
ROOT_DIR2="$HOME/claude-workspace/dingofs-docs"
PORT="${PORT:-8090}"
BIND="${BIND:-0.0.0.0}"
PID_FILE="$SCRIPT_DIR/mdserver.pid"
LOG_FILE="$SCRIPT_DIR/mdserver.log"
BIN="$SCRIPT_DIR/mdserver"

# ── Build if binary is missing or source is newer ────────────
if [ ! -f "$BIN" ] || [ "$SCRIPT_DIR/main.go" -nt "$BIN" ] || [ "$SCRIPT_DIR/index.html" -nt "$BIN" ]; then
  echo "Building mdserver..."
  cd "$SCRIPT_DIR" && go build -o mdserver .
fi

# ── Stop existing process ────────────────────────────────────
if [ -f "$PID_FILE" ]; then
  OLD_PID=$(cat "$PID_FILE")
  if kill -0 "$OLD_PID" 2>/dev/null; then
    echo "Stopping existing process (PID $OLD_PID)..."
    kill "$OLD_PID"
    sleep 0.5
  fi
  rm -f "$PID_FILE"
fi

# ── Start ────────────────────────────────────────────────────
echo "Starting mdserver..."
echo "  Root : $ROOT_DIR"
echo "  Root : $ROOT_DIR2"
echo "  URL  : http://$BIND:$PORT"
echo "  Log  : $LOG_FILE"

nohup "$BIN" --dir "$ROOT_DIR" --dir "$ROOT_DIR2" --port "$PORT" --bind "$BIND" \
  > "$LOG_FILE" 2>&1 &

echo $! > "$PID_FILE"
echo "  PID  : $(cat $PID_FILE)"
echo "Done. Use './stop.sh' to stop."
