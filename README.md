# mdserver

本地 Markdown 文档阅读器，三栏布局：左侧文件树 / 中间渲染预览 / 右侧目录导航。

```
┌──────────┬─────────────────────────┬───────────┐
│  文件树   │      Markdown 预览       │  目录结构  │
│          │                         │           │
│ 📁 3fs   │  # 标题                  │  # 标题   │
│  📁 ch01 │                         │  ## 二级  │
│  📁 ch02 │  内容 · 代码 · 流程图     │  ## 二级  │
│  📄 *.md │                         │           │
└──────────┴─────────────────────────┴───────────┘
```

## 依赖

| 工具 | 版本 | 说明 |
|------|------|------|
| Go   | 1.16+ | 编译器（需支持 `//go:embed`）|

前端依赖已打包到 `static/` 目录，通过 `//go:embed` 嵌入二进制，**无需网络访问**：

- marked.js — Markdown 渲染
- highlight.js — 代码高亮
- mermaid.js — 流程图渲染

## 目录结构

```
mdserver/
├── main.go       # Go Web 服务端（API + 静态文件）
├── index.html    # 单页前端（嵌入到二进制中）
├── static/       # 前端依赖（marked/highlight.js/mermaid，嵌入二进制）
├── go.mod        # Go 模块定义
├── start.sh      # 启动脚本（自动编译 + 后台运行）
├── stop.sh       # 停止脚本
└── README.md     # 本文件
```

## 编译

### 方式一：使用启动脚本（推荐）

`start.sh` 会在源码有变更时自动重新编译，无需手动执行 `go build`。

### 方式二：手动编译

```bash
cd mdserver
go build -o mdserver .
```

编译完成后生成 `mdserver` 可执行文件，可直接运行或拷贝到其他目录。

### 交叉编译

```bash
# 编译 Linux amd64
GOOS=linux GOARCH=amd64 go build -o mdserver-linux .

# 编译 macOS arm64（Apple Silicon）
GOOS=darwin GOARCH=arm64 go build -o mdserver-darwin .
```

## 使用

### 快速启动

```bash
cd mdserver
./start.sh
```

启动后访问 **http://localhost:8090**，日志输出到 `mdserver.log`。

### 停止服务

```bash
./stop.sh
```

### 直接运行（前台，方便调试）

```bash
# 单目录
./mdserver --dir /path/to/docs --port 8090

# 多目录（各目录以其名称作为顶层节点合并展示）
./mdserver --dir /path/to/docs --dir /path/to/notes --port 8090
```

### 命令行参数

| 参数 | 默认值 | 说明 |
|------|--------|------|
| `--dir` | `..`（脚本上级目录）| 要展示的文档根目录，可多次指定 |
| `--port` | `8090` | HTTP 监听端口 |
| `--bind` | `0.0.0.0` | 绑定地址（`127.0.0.1` 仅本机访问）|

### 环境变量（仅对 start.sh 有效）

| 变量 | 默认值 | 示例 |
|------|--------|------|
| `PORT` | `8090` | `PORT=9090 ./start.sh` |
| `BIND` | `0.0.0.0` | `BIND=127.0.0.1 ./start.sh` |

## 功能说明

**文件树（左侧）**
- 自动扫描 `--dir` 目录下所有 `.md` 文件（多目录时各自作为顶层节点）
- 点击 📁 展开/收起目录，点击 📄 加载文件
- 隐藏文件（`.` 开头）和无 `.md` 文件的空目录不显示

**Markdown 预览（中间）**
- 支持 GFM（GitHub Flavored Markdown）：表格、任务列表、删除线等
- 代码块自动语法高亮（100+ 种语言）
- ` ```mermaid ` 代码块自动渲染为流程图 / 时序图 / 状态图等

**目录导航（右侧）**
- 自动提取当前文件的 H1–H4 标题
- 点击跳转到对应章节
- 页面滚动时高亮当前位置的标题

**URL Hash**
- 当前打开的文件路径记录在 URL hash 中（如 `#subdir/file.md`）
- 刷新页面或分享链接后自动恢复文件和滚动位置

## 安全说明

- 只允许访问 `--dir` 指定目录内的文件（防止路径遍历，多目录时各自隔离）
- 只允许读取 `.md` 文件，其他类型文件一律返回 403
