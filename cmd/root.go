package cmd

import (
	"fmt"
	"os"

	"github.com/spf13/cobra"
)

var version = "dev"

// rootCmd 根命令：默认执行 serve（Web 模式）
var rootCmd = &cobra.Command{
	Use:     "speedtest",
	Short:   "TaierSpeedtest 全球网测（泰尔测速）Linux 客户端",
	Version: version,
	Long: `TaierSpeedtest — 国内网络测速工具（对接泰尔测速节点）

默认运行 Web 服务模式，可通过 "cli" 子命令在终端测速。`,
	// 默认子命令：未带子命令时执行 serve
	RunE: func(cmd *cobra.Command, args []string) error {
		return runServe(cmd, args)
	},
}

// Execute 主入口
func Execute() {
	if err := rootCmd.Execute(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
