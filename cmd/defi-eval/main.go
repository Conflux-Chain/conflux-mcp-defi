package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime/debug"
	"strconv"
	"strings"

	"github.com/Conflux-Chain/conflux-mcp-defi/internal/eval"
)

const usage = `用法  defi-eval <命令>
  preview           预览任务、分组和请求上限
  pilot -case 3     试跑一对
  run               正式执行全部任务
  run -case 3       单题重跑三对
  score -latest     离线重评最近一次全量运行
  score -run <编号> 离线重评指定运行

pilot 和 run 会调用模型，可能产生费用。记录和报告保存在 run/eval/ 下。`

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	err := command(ctx, os.Args[1:], os.Stdout)
	stop()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func revision(ctx context.Context) string {
	var commit, suffix string
	if info, ok := debug.ReadBuildInfo(); ok {
		for _, s := range info.Settings {
			switch s.Key {
			case "vcs.revision":
				commit = s.Value
			case "vcs.modified":
				if s.Value == "true" {
					suffix = "+modified"
				}
			}
		}
	}
	if commit != "" {
		return commit + suffix
	}
	// go run may omit VCS settings.
	if data, err := exec.CommandContext(ctx, "git", "rev-parse", "--verify", "HEAD").Output(); err == nil {
		return strings.TrimSpace(string(data))
	}
	return "unknown"
}

func command(ctx context.Context, args []string, out io.Writer) error {
	if len(args) == 0 {
		return errors.New(usage)
	}
	action := args[0]
	flags := flag.NewFlagSet(action, flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	var id int
	var latest bool
	var runID string
	switch action {
	case "-h", "--help", "help":
		_, err := fmt.Fprintln(out, usage)
		return err
	case "preview":
	case "run", "pilot":
		flags.Func("case", "任务编号", func(s string) error {
			n, err := strconv.Atoi(s)
			id = n
			return err
		})
	case "score":
		flags.BoolVar(&latest, "latest", false, "最近一次全量运行")
		flags.StringVar(&runID, "run", "", "运行编号")
	default:
		return errors.New(usage)
	}
	if err := flags.Parse(args[1:]); errors.Is(err, flag.ErrHelp) {
		_, err = fmt.Fprintln(out, usage)
		return err
	} else if err != nil || flags.NArg() != 0 {
		return errors.New(usage)
	}
	root := filepath.Join("run", "eval")
	if action == "score" {
		if flags.NFlag() != 1 || !latest && runID == "" {
			return errors.New(usage)
		}
		file, report, err := eval.Rescore(root, runID)
		if err != nil {
			return err
		}
		return summary(out, file, report)
	}
	pilot := action == "pilot"
	if id == 0 && (pilot || flags.NFlag() > 0) {
		return errors.New("请用 -case 指定有效的任务编号")
	}
	pairs, err := eval.SelectPairs(id, pilot)
	if err != nil {
		return errors.New("任务编号超出范围，请用 preview 查看任务清单")
	}
	cases, err := eval.LoadCases()
	if err != nil {
		return err
	}
	tasks := len(cases)
	if id != 0 {
		tasks = 1
	}
	limits := eval.Limits()
	fmt.Fprintf(out, "%d 项任务，%d 对，%d 次执行，最多 %d 次模型请求（含重试）。\n", tasks, len(pairs), len(pairs)*2, len(pairs)*2*limits.Requests)
	fmt.Fprintf(out, "每次执行上限为 %d 秒、%d 次模型请求、%d 次业务工具调用。\n", limits.Seconds, limits.Requests, limits.Tools)
	fmt.Fprintln(out, "A 组使用通用工具，B 组额外接入本地 DeFi MCP。两组使用相同的固定数据。")
	if action == "preview" {
		for _, c := range cases {
			fmt.Fprintf(out, "%2d. [%d] %s\n", c.ID, c.ChainID, c.Prompt)
		}
		return nil
	}
	model, err := loadConfig()
	if err != nil {
		return err
	}
	fmt.Fprintln(out, "即将调用模型，可能产生费用。")
	dir, report, err := eval.Evaluate(ctx, root, revision(ctx), model, id, pilot)
	if err != nil {
		if dir != "" {
			fmt.Fprintln(out, "运行目录", dir)
		}
		return err
	}
	return summary(out, filepath.Join(dir, "report.md"), report)
}

func summary(out io.Writer, file string, r eval.Report) error {
	_, err := fmt.Fprintf(out, "共 %d 对，可比较耗时和 Token 的有 %d 对，未验证 %d 对。报告见 %s\n", len(r.Pairs), r.Comparable, r.Unverified, file)
	return err
}
