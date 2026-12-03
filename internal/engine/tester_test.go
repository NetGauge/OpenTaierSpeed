package engine

import (
	"net"
	"testing"
	"time"
)

func TestSanitizeTCP(t *testing.T) {
	cases := []struct {
		name      string
		icmp, tcp latencyStats
		want      float64
	}{
		{"正常", latencyStats{avgMS: 19}, latencyStats{avgMS: 21.3}, 21.3},
		{"本地代理短路(0.03ms)", latencyStats{avgMS: 19}, latencyStats{avgMS: 0.03}, -1},
		{"本地代理短路(0.1ms)", latencyStats{avgMS: 19}, latencyStats{avgMS: 0.1}, -1},
		{"远离ICMP 10倍以上", latencyStats{avgMS: 30}, latencyStats{avgMS: 2}, -1},
		{"接近但略快", latencyStats{avgMS: 19}, latencyStats{avgMS: 2.5}, 2.5},
		{"TCP失败", latencyStats{avgMS: 19}, latencyStats{avgMS: -1, lossPct: 100}, -1},
		{"ICMP不可用时不比值", latencyStats{avgMS: -1}, latencyStats{avgMS: 0.5}, 0.5},
	}
	for _, c := range cases {
		got := sanitizeTCP(c.icmp, c.tcp)
		if got.avgMS != c.want {
			t.Errorf("%s: got %.3f want %.3f", c.name, got.avgMS, c.want)
		}
	}
}

func TestStatsFromSamples(t *testing.T) {
	if got := statsFromSamples(nil, 5); got.avgMS != -1 || got.lossPct != 100 {
		t.Fatalf("空样本应判为不可用: %+v", got)
	}
	got := statsFromSamples([]float64{20, 22, 24}, 4)
	if got.avgMS != 22 || got.lossPct != 25 {
		t.Fatalf("avg/loss 计算错误: %+v", got)
	}
}

// 模拟“本地代理接管握手”场景：本地回环握手 < 0.2ms 会被过滤，
// 应用层探测则能测到真实往返（这里用延迟 30ms 响应的本地服务模拟远端）。
func TestTCPProxyShortCircuit(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				buf := make([]byte, 64)
				_, _ = c.Read(buf)
				time.Sleep(30 * time.Millisecond)
				_, _ = c.Write([]byte("HTTP/1.1 200 OK\r\n\r\n"))
			}(c)
		}
	}()
	port := ln.Addr().(*net.TCPAddr).Port

	hs := tcpStats("127.0.0.1", port, 3)
	if hs.avgMS != -1 {
		t.Fatalf("回环握手应被判为无效(本地代理)，实际 %+v", hs)
	}
	app := httpTCPStats("127.0.0.1", port, 3)
	if app.avgMS < 25 || app.avgMS > 300 {
		t.Fatalf("应用层往返应约 30ms，实际 %.2f", app.avgMS)
	}
}
