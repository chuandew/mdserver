#!/usr/bin/env bash
set -e

SCRIPT_DIR="$(cd "$(dirname "$0")" && pwd)"
ROOT_DIR="$HOME/KnowledgeLibrary"
# 2026-07-31：由 claude-workspace/dingofs-docs 扩到整个 claude-workspace，
# 这样各子项目的 CLAUDE.md / README.md 也能在线看（dingofs-docs 仍在其下）。
# 遍历成本可忽略：非隐藏条目仅 ~1.5k；.git 被 buildTree 的 "." 前缀规则跳过，
# runtime/ 无 .md 故不进树。
ROOT_DIR2="$HOME/claude-workspace"
ROOT_DIR3="dingo-stor-docs=$HOME/dingo-stor/docs"
ROOT_DIR4="$HOME/workspace/filesystem-arena"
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
echo "  Root : $ROOT_DIR3"
echo "  Root : $ROOT_DIR4"
echo "  URL  : http://$BIND:$PORT"
echo "  Log  : $LOG_FILE"

if command -v setsid >/dev/null 2>&1; then
  setsid "$BIN" --dir "$ROOT_DIR" --dir "$ROOT_DIR2" --dir "$ROOT_DIR3" --dir "$ROOT_DIR4" --port "$PORT" --bind "$BIND" \
    </dev/null > "$LOG_FILE" 2>&1 &
  echo $! > "$PID_FILE"
elif command -v python3 >/dev/null 2>&1; then
  python3 -c 'import subprocess, sys
with open(sys.argv[1], "wb") as log:
    p = subprocess.Popen(sys.argv[2:], stdin=subprocess.DEVNULL, stdout=log, stderr=subprocess.STDOUT, start_new_session=True, close_fds=True)
print(p.pid)' \
    "$LOG_FILE" "$BIN" --dir "$ROOT_DIR" --dir "$ROOT_DIR2" --dir "$ROOT_DIR3" --dir "$ROOT_DIR4" --port "$PORT" --bind "$BIND" \
    > "$PID_FILE"
else
  nohup "$BIN" --dir "$ROOT_DIR" --dir "$ROOT_DIR2" --dir "$ROOT_DIR3" --dir "$ROOT_DIR4" --port "$PORT" --bind "$BIND" \
    </dev/null > "$LOG_FILE" 2>&1 &
  echo $! > "$PID_FILE"
fi
echo "  PID  : $(cat $PID_FILE)"
echo "Done. Use './stop.sh' to stop."
