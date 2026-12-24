#!/usr/bin/env bash
set -eu

# 切换到项目根目录下
cd -- "$(dirname -- "${BASH_SOURCE[0]}")/.."

OUTPUT_DIR="./run"
BINARY_FILE="$OUTPUT_DIR/defi-mcp"
LOG_FILE="$OUTPUT_DIR/defi-mcp.log"
PID_FILE="$OUTPUT_DIR/defi-mcp.pid"

# 可选参数：-u 表示在启动前先拉取最新代码，并重新编译程序。
if [[ "${1:-}" == "-u" ]]; then
    echo "📥 更新代码并重新编译程序……"
    git pull --ff-only
    echo "🔨 正在编译程序……"
    go build -o "$BINARY_FILE" ./cmd/defi-mcp
    echo "✅ 代码更新并重新编译完成。"
fi

# 停止旧进程（如果存在）
if [[ -s "$PID_FILE" ]]; then
    OLD_PID=$(cat "$PID_FILE")
    kill "$OLD_PID"
    rm -f "$PID_FILE"
    sleep 1
    echo "🛑 已停止旧进程，PID: $OLD_PID"
fi

# 启动程序并将输出重定向到日志文件
nohup "$BINARY_FILE" >>"$LOG_FILE" 2>&1 &
PID=$!
echo "🚀 程序已经启动，PID: $PID"
echo "$PID" >"$PID_FILE"
sleep 1
tail "$LOG_FILE"
