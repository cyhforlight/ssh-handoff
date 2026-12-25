package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"text/tabwriter"
	"time"
)

const defaultTimeout = time.Minute

const (
	directOpenUsage = "ssh-handoff open --host HOST --user USER [--port PORT] [--identity FILE]\n                   [--mode exec|shell-pty] [--note NOTE]"
	runUsage        = "ssh-handoff run [--stream] [--timeout DURATION] <session-id> <command|->"
	copyUsage       = "ssh-handoff copy upload <session-id> <local-path> <remote-path>\n  ssh-handoff copy download <session-id> <remote-path> <local-path>"
	listUsage       = "ssh-handoff list"
	closeUsage      = "ssh-handoff close <session-id>"
)

func main() {
	os.Exit(runCLI(os.Args[1:], os.Stdin, os.Stdout, os.Stderr))
}

func runCLI(args []string, stdin *os.File, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		writeText(stderr, "usage: ssh-handoff <open|run|copy|list|close> ...\n")
		return 2
	}
	if len(args) == 1 && isHelpFlag(args[0]) {
		return writeHelp("", stdout, stderr)
	}
	if len(args) == 2 && isHelpFlag(args[1]) {
		return writeHelp(args[0], stdout, stderr)
	}

	registry := newSessionRegistry()

	switch args[0] {
	case "open":
		return openCommand(registry, args[1:], stdin, stdout, stderr)
	case "run":
		return runCommand(registry, args[1:], stdin, stdout)
	case "copy":
		return copyCommand(registry, args[1:], stdout, stderr)
	case "list":
		return listCommand(registry, args[1:], stdout, stderr)
	case "close":
		return closeCommand(registry, args[1:], stdout, stderr)
	default:
		writeTextf(stderr, "ssh-handoff: unknown command %q\n", args[0])
		return 2
	}
}

func openCommand(registry *sessionRegistry, args []string, stdin *os.File, stdout, stderr io.Writer) int {
	options, err := parseOpenArguments(args)
	if err != nil {
		writeTextf(stderr, "ssh-handoff open: %v\n", err)
		return 2
	}

	session, err := registry.create(options)
	if err != nil {
		writeTextf(stderr, "ssh-handoff open: %v\n", err)
		return 2
	}
	defer registry.removeFiles(session.ID)

	writeTextf(stderr, "[ssh-handoff] session %s\n", session.ID)
	if session.Note != "" {
		writeTextf(stderr, "[ssh-handoff] note: %s\n", session.Note)
	}
	writeText(stderr, "[ssh-handoff] 登录后即可用 run。需要保活时，在空闲的 Shell 提示符下按 Ctrl-]。\n")

	return serveOpenSession(registry, session, stdin, stdout, stderr)
}

func parseOpenArguments(args []string) (sessionSpec, error) {
	flags := flag.NewFlagSet("open", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	host := flags.String("host", "", "SSH host")
	user := flags.String("user", "", "SSH user")
	port := flags.Int("port", 22, "SSH port")
	identity := flags.String("identity", "", "identity file")
	profile := flags.String("profile", "", "OpenSSH profile")
	note := flags.String("note", "", "session note")
	modeText := flags.String("mode", string(modeExec), "exec or shell-pty")
	if err := flags.Parse(args); err != nil {
		return sessionSpec{}, err
	}
	if flags.NArg() != 0 {
		return sessionSpec{}, errors.New("usage: " + openUsage)
	}

	present := make(map[string]bool)
	flags.Visit(func(flag *flag.Flag) {
		present[flag.Name] = true
	})
	connection := connectionSpec{
		Host:     *host,
		User:     *user,
		Port:     *port,
		Identity: *identity,
	}
	if present["profile"] {
		if *profile == "" {
			return sessionSpec{}, errors.New("profile is required")
		}
		for _, name := range []string{"host", "user", "port", "identity"} {
			if present[name] {
				return sessionSpec{}, fmt.Errorf("--profile cannot be combined with --%s", name)
			}
		}
		connection = connectionSpec{Profile: *profile}
	}
	return sessionSpec{Connection: connection, Note: *note, Mode: executionMode(*modeText)}, nil
}

func runCommand(registry *sessionRegistry, args []string, stdin io.Reader, stdout io.Writer) int {
	flags := flag.NewFlagSet("run", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	timeout := flags.Duration("timeout", defaultTimeout, "command timeout")
	stream := flags.Bool("stream", false, "stream output as NDJSON")
	parseErr := flags.Parse(args)
	output := newRunOutput(stdout, *stream)
	if parseErr != nil {
		return writeRunError(output, "invalid_arguments", parseErr)
	}
	if flags.NArg() != 2 {
		return writeRunError(output, "invalid_arguments", errors.New("usage: "+runUsage))
	}
	if *timeout <= 0 {
		return writeRunError(output, "invalid_arguments", errors.New("timeout must be greater than zero"))
	}
	session, err := registry.resolve(flags.Arg(0))
	if err != nil {
		return writeRunSessionError(output, err)
	}

	command := flags.Arg(1)
	if command == "-" {
		data, err := io.ReadAll(stdin)
		if err != nil {
			return writeRunError(output, "local_error", fmt.Errorf("read command from stdin: %w", err))
		}
		command = normalizeStdinCommand(data)
	}

	status, err := executeSession(session, command, *timeout, output)
	if err != nil {
		return writeRunExecutionError(output, err)
	}
	if err := output.writeResult(status); err != nil {
		return 2
	}
	if status.TimedOut {
		return 124
	}
	if status.ExitCode != nil && *status.ExitCode != 0 {
		if *status.ExitCode > 0 && *status.ExitCode <= 255 {
			return *status.ExitCode
		}
		return 1
	}
	return 0
}

func normalizeStdinCommand(data []byte) string {
	return strings.ReplaceAll(string(data), "\r\n", "\n")
}

func listCommand(registry *sessionRegistry, args []string, stdout, stderr io.Writer) int {
	if len(args) != 0 {
		writeTextf(stderr, "usage: %s\n", listUsage)
		return 2
	}
	sessions, err := registry.list()
	if err != nil {
		writeTextf(stderr, "ssh-handoff list: %v\n", err)
		return 2
	}

	writer := tabwriter.NewWriter(stdout, 0, 4, 2, ' ', 0)
	writeText(writer, "ID\tMODE\tCONNECTION\tNOTE\n")
	sanitize := strings.NewReplacer("\t", " ", "\r", " ", "\n", " ")
	for _, session := range sessions {
		writeTextf(writer, "%s\t%s\t%s\t%s\n",
			session.ID,
			session.Mode,
			sanitize.Replace(session.Connection.label()),
			sanitize.Replace(session.Note),
		)
	}
	_ = writer.Flush()
	return 0
}

func closeCommand(registry *sessionRegistry, args []string, stdout, stderr io.Writer) int {
	if len(args) != 1 {
		writeTextf(stderr, "usage: %s\n", closeUsage)
		return 2
	}
	session, err := registry.resolve(args[0])
	if err != nil {
		writeTextf(stderr, "ssh-handoff close: %v\n", err)
		return 2
	}
	if err := closeSession(session); err != nil {
		writeTextf(stderr, "ssh-handoff close: %v\n", err)
		return 2
	}
	writeTextf(stdout, "closed %s\n", session.ID)
	return 0
}

func isHelpFlag(argument string) bool {
	return argument == "-h" || argument == "--help"
}

func writeHelp(command string, stdout, stderr io.Writer) int {
	text, ok := helpText(command)
	if !ok {
		writeTextf(stderr, "ssh-handoff: unknown command %q\n", command)
		return 2
	}
	writeText(stdout, text)
	return 0
}

func helpText(command string) (string, bool) {
	switch command {
	case "":
		return `ssh-handoff 让你和本机的 AI Agent 共用一条 SSH 连接。

用法
  ` + openUsage + `
  ` + runUsage + `
  ` + copyUsage + `
  ` + listUsage + `
  ` + closeUsage + `

命令
  open   登录服务器并保持会话开启
  run    在新通道中执行非交互命令
  copy   通过 exec 会话上传或下载单个文件
  list   查看本机的会话和备注
  close  结束会话并关闭 SSH 连接

会话 ID 不区分大小写。使用 ssh-handoff <command> --help 查看命令帮助。
源码 https://github.com/cyhforlight/ssh-handoff
`, true
	case "open":
		return `在当前终端登录服务器。登录后保持窗口开启，把会话 ID 告诉 Agent。

用法
  ` + openUsage + `

选项
  --host HOST       主机名、IPv4 或 IPv6 地址
  --user USER       远端用户名
  --port PORT       SSH 端口（默认 22）
  --identity FILE   私钥文件路径
  --mode MODE       默认 exec。远端只接受 Shell 请求时可用 shell-pty
  --note NOTE       在 list 中显示的备注
` + platformOpenHelp + `
登录后即可使用 run。shell-pty 要求新通道能直接进入目标 Shell。
需要保活时，在空闲的 Shell 提示符下按 Ctrl-] 进入托管。
托管期间会屏蔽普通键盘输入。再次按 Ctrl-] 恢复交互。
`, true
	case "run":
		return `在独立通道中执行一条非交互命令，默认返回 JSON 结果。

用法
  ` + runUsage + `

选项
  --stream             以 NDJSON 逐条输出事件，最后一条为 result 或 error
  --timeout DURATION   本地等待时限（默认 1m，可写 30s、2m 等）

用 - 代替命令，从标准输入读取完整脚本。
需要特定目录或环境变量时，请在命令中指定。
执行模式由 open 选定。shell-pty 的退出码只反映临时 Shell 的退出状态。
超时后远端进程可能仍在运行，请先检查远端状态再决定是否重试。
`, true
	case "copy":
		return `通过 exec 会话传输单个普通文件。源路径在前，目标路径在后。

用法
  ` + copyUsage + `

目标路径须包含文件名。远端路径按字面值处理，不展开 ~、变量或通配符。
远端需要 POSIX Shell 和 cat、mv、rm。
上传提交未确认时，远端文件可能已经替换，请先核对目标再决定是否重试。
`, true
	case "list":
		return `列出本地 open 进程持有的会话，包括尚未完成登录的会话。

用法
  ` + listUsage + `

表格显示会话 ID、执行模式、连接目标和备注。
`, true
	case "close":
		return `结束指定会话并关闭 SSH 连接。正在执行的命令和文件传输可能中断。

用法
  ` + closeUsage + `
`, true
	default:
		return "", false
	}
}

func writeRunSessionError(output runOutput, err error) int {
	if errors.Is(err, errSessionNotFound) {
		return writeRunError(output, "session_not_found", err)
	}
	return writeRunError(output, "local_error", err)
}

func writeRunExecutionError(output runOutput, err error) int {
	if _, ok := errors.AsType[*sessionUnavailableError](err); ok {
		return writeRunError(output, "session_unavailable", err)
	}
	return writeRunError(output, "execution_error", err)
}

func writeRunError(output runOutput, code string, err error) int {
	_ = output.writeError(code, err)
	return 2
}

func writeText(output io.Writer, value string) {
	_, _ = io.WriteString(output, value)
}

func writeTextf(output io.Writer, format string, args ...any) {
	_, _ = fmt.Fprintf(output, format, args...)
}
