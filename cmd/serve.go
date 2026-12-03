package cmd

import (
	"fmt"
	"os"
	"strconv"

	"github.com/spf13/cobra"

	"taierspeedtest/internal/web"
)

var (
	serveHost string
	servePort int
)

// serveCmd Web 服务模式（默认模式）
var serveCmd = &cobra.Command{
	Use:   "serve",
	Short: "启动 Web 服务模式（默认）",
	RunE:  runServe,
}

func runServe(cmd *cobra.Command, args []string) error {
	host := serveHost
	port := servePort
	// 环境变量 PORT 优先级高于 --port 默认值，但低于显式 --port 标志
	if !cmd.Flags().Changed("port") {
		if p := os.Getenv("PORT"); p != "" {
			if v, err := strconv.Atoi(p); err == nil && v > 0 && v < 65536 {
				port = v
			}
		}
	}
	if !cmd.Flags().Changed("host") {
		if h := os.Getenv("HOST"); h != "" {
			host = h
		}
	}
	return web.Run(host, port)
}

func init() {
	serveCmd.Flags().StringVar(&serveHost, "host", "0.0.0.0", "监听地址")
	serveCmd.Flags().IntVar(&servePort, "port", 8080, "监听端口（可由环境变量 PORT 覆盖）")
	rootCmd.AddCommand(serveCmd)
	_ = fmt.Sprint()
}
