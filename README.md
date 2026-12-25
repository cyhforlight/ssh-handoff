# ssh-handoff

ssh-handoff 让你和本机的 AI Agent 共用一条 SSH 连接。

用 `ssh-handoff open` 登录服务器，照常输入密码、完成多因素认证，或在堡垒机的菜单里选择主机。登录后，把会话 ID 和任务一起发给 Agent。

Agent 在独立的通道里执行命令、传输文件。你可以一边在原来的终端里编辑配置，一边让 Agent 查看日志。

[快速开始](#快速开始) · [托管与保活](#托管与保活) · [执行模式](#执行模式) · [命令参考](#命令参考) · [给 Agent 的提示词](#给-agent-的提示词) · [设计说明](docs/PROJECT.md)

## 安装

使用 Go 1.26 或更高版本安装。

```sh
go install github.com/cyhforlight/ssh-handoff@latest
```

| 运行环境 | SSH 客户端 |
| --- | --- |
| Linux、macOS、WSL | 支持 `ControlMaster` 和 `ControlPath` 的系统 OpenSSH |
| 原生 Windows（Windows 10 1809 及以上） | Plink 0.84 或更高版本 |

在 Windows 上，可用环境变量 `SSH_HANDOFF_PLINK` 指定 `plink.exe` 的完整路径。未指定时，ssh-handoff 依次在 `ssh-handoff.exe` 所在目录、该目录下的 `bin` 子目录和 `PATH` 中查找。

<details>
<summary>从源码构建</summary>

在仓库根目录运行对应平台的构建命令。

```sh
# Linux、macOS、WSL
go build -o ssh-handoff .
```

```powershell
# Windows
go build -o ssh-handoff.exe .
```

从当前目录运行时，把下文的 `ssh-handoff` 换成 `./ssh-handoff` 或 `.\ssh-handoff.exe`。

</details>

## 快速开始

### 1. 登录服务器

在本机终端运行 `open`，填入服务器地址和用户名。如果平时先登录堡垒机，再从菜单里选服务器，就填堡垒机的地址和登录账号。

```sh
ssh-handoff open --host app-01.example.com --user operator
```

`open` 会先显示四位会话 ID，再启动 SSH 客户端。

```text
[ssh-handoff] session A3B4
```

在这个窗口完成登录，等目标服务器的 Shell 提示符出现后再继续。会话结束前，请保持窗口开启。

### 2. 让 Agent 检查磁盘空间

Agent 需要和你使用同一个本地账号。如果它在容器或 WSL 中运行，可以先让它用 [`ssh-handoff list`](#list) 确认能找到这个会话。

把下面的会话 ID、主机名和用户名换成实际值，再把这段话发给 Agent。

> 请用 ssh-handoff 会话 `A3B4` 帮我看看根分区还剩多少空间。先确认主机名是 `app-01`、当前用户是 `operator`。如果对不上或出现选机菜单，就停下来告诉我。只做检查，查完请保持连接。

每次 `run` 都会打开新通道。堡垒机未必会沿用你在菜单里选过的主机，所以要先核对目标。下面是 Agent 可以执行的两条命令，你也可以在另一个本地终端逐条试一试。

```sh
ssh-handoff run A3B4 'hostname && whoami'
ssh-handoff run A3B4 'df -h /'
```

### 3. 结束会话

在原来的终端退出登录，回到本机提示符。如果退出服务器后又回到了菜单，还要退出堡垒机。

也可以在另一个本地终端运行 `close`。

```sh
ssh-handoff close A3B4
```

## 工作原理

一个 `open` 进程维持一条 SSH 连接。你和 Agent 使用这条连接上的不同通道。

```text
已认证的 SSH 连接
├── 原始 Shell    人工登录、交互和保活
├── run           每次命令使用独立通道
└── copy          通过 exec 通道传输单个文件
```

每次 `run` 的初始目录和环境都由服务端决定。即使你已经在原来的终端里进入了 `/srv/app`，Agent 仍需在自己的命令里切换目录。

```sh
ssh-handoff run A3B4 'cd /srv/app && git status --short'
```

如果把示例中的 `cd` 和 `git status` 拆成两次 `run`，第二次又会从初始目录开始。要沿用工作目录或环境变量，请把相关步骤写在同一条命令或脚本里。互不依赖的命令可以并发执行。

### 托管与保活

即使 Agent 还在其他通道里工作，有些堡垒机也会因原始 Shell 长时间没有输入而断开连接。

需要保活时，先退出编辑器、`htop` 等交互程序，确认 **Shell 正在等待输入，命令行为空**。此时按 `Ctrl-]` 进入托管，再按一次恢复交互。无论是否托管，Agent 都能执行命令。

托管期间，ssh-handoff 会屏蔽普通键盘输入，每 10 分钟向原始 Shell 发送一条空命令（`:`）。进入和退出托管时也会各发送一次。

### 执行模式

默认使用 `exec`。如果堡垒机或设备允许登录 Shell，却拒绝 SSH 的 `exec` 请求，可在 `open` 时指定 `--mode shell-pty`。会话建立后无法更改执行模式。

| | `exec`（默认） | `shell-pty` |
| --- | --- | --- |
| 执行方式 | 直接向服务器提交命令 | 在带伪终端的临时 Shell 里依次输入命令和 `exit` |
| 输出 | `stdout` 和 `stderr` 分开返回 | 终端输出合并在 `output` 中 |
| 退出码 | 通常是远端命令的退出码 | 临时 Shell 的退出码 |
| 文件传输 | 支持 | 不支持 |

`shell-pty` 要求新通道能直接进入目标 Shell。如果新通道先显示选机菜单，发出的命令就会成为菜单的输入。

两种模式下的 `run` 都只支持非交互命令。需要操作菜单、输入密码或使用全屏程序时，请回到原来的终端。

## 命令参考

会话 ID 不区分大小写。`ssh-handoff --help` 列出所有命令，`ssh-handoff <command> --help` 显示单个命令的用法。

`run` 将结果和错误都写入标准输出（`stdout`）。`copy`、`list` 和 `close` 失败时将错误信息写入标准错误（`stderr`），并以非零状态退出。

### `open`

```text
ssh-handoff open --host HOST --user USER [--port PORT] [--identity FILE]
                 [--mode exec|shell-pty] [--note NOTE]
ssh-handoff open --profile NAME [--mode exec|shell-pty] [--note NOTE]
```

用 `--mode` 选择[执行模式](#执行模式)，用 `--note` 添加备注，方便在 [`list`](#list) 中辨认会话。

#### 直接连接

所有平台都支持直接连接。用 `--host` 指定主机名、IPv4 或 IPv6 地址，用 `--user` 指定远端用户名。端口默认为 22。`--identity` 指向当前 SSH 客户端可以读取的私钥文件。

```sh
ssh-handoff open --host 2001:db8::10 --user operator --port 2222
ssh-handoff open --host internal.example.com --user operator --identity ~/.ssh/id_ed25519
```

#### OpenSSH 主机别名

在 Linux、macOS 和 WSL 上，如果平时用 `ssh myserver` 登录，可以直接用 `--profile myserver`。

```sh
ssh-handoff open --profile myserver
ssh-handoff open --profile jump-alias --mode shell-pty --note '生产环境'
```

OpenSSH 会从 `~/.ssh/config` 读取 `HostName`、`User`、`Port`、`IdentityFile`、`ProxyJump` 等配置。`--profile` 不能与 `--host`、`--user`、`--port` 或 `--identity` 同时使用。

`RemoteCommand` 只在 `open` 登录时生效。`run` 和 `copy` 会为各自的通道清除这项设置。

#### 原生 Windows

ssh-handoff 通过 Plink 直接连接，不支持 `--profile`，也不加载用户保存的 PuTTY 会话。

同一本地账号下，远端用户名、主机和端口都相同的会话只能开一个，即使使用不同的私钥或执行模式。

### `run`

```text
ssh-handoff run [--stream] [--timeout DURATION] <session-id> <command|->
```

`run` 默认在命令结束后返回一个 JSON 对象。本地等待时限为 1 分钟，可用 `--timeout` 调整。

```sh
ssh-handoff run --timeout 2m A3B4 'kubectl get nodes -o wide'
```

#### 从标准输入读取脚本

遇到多层引号或多行脚本时，可以用 `-` 代替命令参数，从本地标准输入读取脚本。

```sh
ssh-handoff run A3B4 - < deploy.sh
```

在 PowerShell 中可以通过管道传入脚本。

```powershell
Get-Content -Raw -Encoding utf8 .\deploy.sh | ssh-handoff run A3B4 -
```

`-Encoding utf8` 指定脚本文件的编码。如果中文显示异常，还要检查 PowerShell 与外部程序之间是否以 UTF-8 传递文本。

`run` 读完整个脚本后才开始执行，不会继续向远端程序转发本地输入。需要提权时可用 `sudo -n`，让需要密码的操作直接报错。

#### 如何判断结果

以快速开始中的 `hostname && whoami` 为例，`exec` 模式分别返回标准输出和标准错误。

```json
{
  "session": "A3B4",
  "mode": "exec",
  "exit_code": 0,
  "timed_out": false,
  "stdout": "app-01\noperator\n",
  "stderr": ""
}
```

在 `shell-pty` 会话里执行同一条命令，`output` 会包含整段终端输出，其中可能夹杂启动信息、提示符、命令回显和控制字符。

```json
{
  "session": "B5C6",
  "mode": "shell-pty",
  "exit_code": 0,
  "timed_out": false,
  "output": "$ hostname && whoami\r\napp-01\r\noperator\r\n$ exit\r\n"
}
```

先检查 `timed_out`。未超时时，`exit_code` 记录本地 SSH 客户端的退出码。

- `exec` 通常会传回远端命令的退出码。OpenSSH 自身出错时，常见的退出码是 255。
- `shell-pty` 返回的是临时 Shell 的退出码。**即使退出码为 0，也要结合输出或远端的实际变化确认命令是否成功。**

#### 流式输出

长时间运行的命令可加 `--stream`，边执行边读取输出。

```sh
ssh-handoff run --stream --timeout 10m A3B4 'docker compose pull'
```

输出采用 NDJSON 格式，每行都是一条完整的 JSON 事件。`exec` 会发送 `stdout` 和 `stderr` 事件，`shell-pty` 会发送 `output` 事件。

```jsonl
{"type":"stdout","data":"pulling api\n"}
{"type":"stderr","data":"warning: retrying\n"}
{"type":"result","session":"A3B4","mode":"exec","exit_code":0,"timed_out":false}
```

`data` 是从对应输出流中读到的一段文本。一行输出可能分散在几条事件中，一条事件也可能包含多行。

最后一条事件是 `result` 或 `error`，不会重复之前的输出。收到 `result` 后仍要检查 `timed_out` 和 `exit_code`。如果没有收到结束事件，请到远端核实执行结果。

#### 退出码、超时与错误

`run` 通常沿用 SSH 客户端的退出码。远端命令即使以非零状态退出，仍会有一份执行结果。相同的退出码也可能来自工具本身，脚本和 Agent 需要结合 JSON 判断。下表以 `exec` 模式为例。

| 情况 | `ssh-handoff` 退出码 | JSON 中的关键字段 |
| --- | --- | --- |
| 远端执行 `exit 2` | 2 | `"exit_code": 2` |
| 找不到会话 | 2 | `error.code` 为 `session_not_found` |
| 远端执行 `exit 124` | 124 | `"timed_out": false`，`"exit_code": 124` |
| 本地超时 | 124 | `"timed_out": true`，`"exit_code": null` |

`run` 读完命令并检查过共享连接后才开始计时。**本地超时只会终止本次 SSH 调用，远端进程可能仍在运行。** 请按 `warning` 字段的提示核查远端进程和操作结果，再决定是否重试。

参数有误、找不到会话或本地执行失败时，`run` 返回含 `error` 字段的 JSON 对象，并以状态码 2 退出。

```json
{
  "error": {
    "code": "session_not_found",
    "message": "session not found: A3B4"
  }
}
```

`error.code` 的取值包括 `invalid_arguments`、`session_not_found`、`session_unavailable`、`execution_error` 和 `local_error`。流式模式下，错误事件还包含 `"type": "error"`。

### `copy`

`copy` 仅支持 `exec` 会话，每次传输一个普通文件。上传和下载都先写源路径，再写目标路径。

```sh
ssh-handoff copy upload A3B4 ./app.tar /tmp/app.tar
ssh-handoff copy download A3B4 /var/log/app.log ./app.log
```

目标路径必须包含文件名。远端路径可以是绝对路径，也可以相对于远端初始目录。`copy` 按字面值使用远端路径，不展开 `~`、环境变量或通配符。

文件按原始字节传输。源路径是符号链接时，传输的是它指向的文件内容。`copy` 不保留文件属性，也不支持目录、进度显示或断点续传。

远端需要 POSIX Shell 和 `cat`、`mv`、`rm`。上传时，远端启动脚本不能提前读走标准输入。下载时，标准输出里不能夹带登录提示等额外内容。`copy` 只检查传输边界，不校验文件内容。

成功时输出一行确认信息，如 `copied upload via A3B4`。

#### 传输中断后怎么办

接收端先把内容写进目标目录下的临时文件，确认传输成功后再替换目标。传输中断时，目录里可能留下文件名含 `.ssh-handoff-` 的临时文件。

- 下载失败或上传在提交前失败时，原有目标文件保持不变。
- 如果看到 **`upload commit unconfirmed`**，远端可能已经替换了目标文件。请先核对文件内容，再决定是否重试。

### `list`

```sh
ssh-handoff list
```

```text
ID    MODE       CONNECTION                      NOTE
A3B4  exec       operator@app-01.example.com:22
B5C6  shell-pty  profile jump-alias              生产环境
```

`list` 只检查本地的 `open` 进程是否仍在运行，因此也会列出尚未完成登录的会话。

如果 Agent 在容器、另一个 WSL 实例或不同的 Windows 登录环境中运行，它能访问的本地资源可能和你不同。

- 找不到会话时，检查 Agent 和 `open` 是否使用同一个目录存放会话记录。
- 能看到会话却无法复用连接时，先确认登录已完成，再检查 Agent 能否访问 OpenSSH 的控制套接字或 Plink 的共享管道。

### `close`

```sh
ssh-handoff close A3B4
```

关闭指定会话及其 SSH 连接，可能中断正在执行的命令或文件传输。成功时输出 `closed A3B4`。

## 给 Agent 的提示词

可以把这段提示词和会话 ID、具体任务一起发给 Agent。

```text
请用本机的 ssh-handoff 操作服务器。把下面的 <ID> 换成我提供的会话 ID。
如果我没有指定 ID，先用 ssh-handoff list 查看连接和备注。无法确定时请问我。
先用 ssh-handoff run <ID> 'hostname && whoami' 核对主机名和当前用户。
如果目标不符或出现选机菜单，请停下来告诉我。

用 ssh-handoff run <ID> '<command>' 执行非交互命令。
- 每次 run 都从初始环境开始。请在命令里切换目录、设置所需的环境变量。
- 用 ssh-handoff run <ID> - 从标准输入读取多行脚本。
- 需要提权时用 sudo -n。遇到权限问题或需要人工确认时告诉我。

请读取 run 返回的 JSON，检查 error、timed_out 和 exit_code。
- 耗时较长的命令可用 ssh-handoff run --stream --timeout 10m <ID> '<command>'。
- 流式输出为 NDJSON，请读到 result 或 error 事件。
- 超时或输出中断时，先核查远端进程和操作结果，再决定是否重试。
- shell-pty 的退出码只反映临时 Shell 的状态，还要结合输出或远端的实际变化判断。

只有 exec 会话支持文件传输，每次传输一个普通文件。
- 上传用 ssh-handoff copy upload <ID> <LOCAL> <REMOTE>
- 下载用 ssh-handoff copy download <ID> <REMOTE> <LOCAL>
- 如果看到 upload commit unconfirmed，先核对远端文件，再决定是否重试。

任务完成后保持会话开启，除非我明确要求关闭。
```

关于连接的生命周期、平台差异和设计取舍，见[设计说明](docs/PROJECT.md)。
