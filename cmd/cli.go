package cmd

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"github.com/spf13/cobra"

	"taierspeedtest/internal/cli"
	"taierspeedtest/internal/engine"
)

var (
	cliNode string
	cliList bool
	cliJSON bool
)

// cliCmd 终端测速模式
var cliCmd = &cobra.Command{
	Use:     "cli",
	Aliases: []string{"test"},
	Short:   "终端测速模式",
	RunE: func(cmd *cobra.Command, args []string) error {
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer stop()
		eng := engine.New()
		if cliList {
			nodes, err := eng.Nodes(ctx, false)
			if err != nil {
				return err
			}
			cli.NewRenderer().PrintNodes(nodes)
			return nil
		}
		if err := cli.RunCLITest(ctx, eng, cliNode, cliJSON); err != nil {
			return fmt.Errorf("测速失败: %w", err)
		}
		return nil
	},
}

func init() {
	cliCmd.Flags().StringVar(&cliNode, "node", "", "指定节点 ID 或名称关键词（不传则自动选择）")
	cliCmd.Flags().BoolVar(&cliList, "list", false, "仅列出可用节点表格并退出")
	cliCmd.Flags().BoolVar(&cliJSON, "json", false, "以纯 JSON 格式输出结果")
	rootCmd.AddCommand(cliCmd)
}
