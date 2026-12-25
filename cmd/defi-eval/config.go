package main

import (
	"errors"
	"net/url"
	"os"
	"strconv"
	"strings"

	"github.com/joho/godotenv"

	"github.com/Conflux-Chain/conflux-mcp-defi/internal/eval"
)

func loadConfig() (eval.Chat, error) {
	file, err := godotenv.Read(".env")
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return eval.Chat{}, errors.New("无法读取或解析 .env")
	}
	var c eval.Chat
	for _, item := range []struct {
		key string
		dst *string
	}{
		{"DEFI_EVAL_BASE_URL", &c.BaseURL}, {"DEFI_EVAL_MODEL", &c.Model}, {"DEFI_EVAL_API_KEY", &c.APIKey},
	} {
		v, ok := os.LookupEnv(item.key)
		if !ok {
			v = file[item.key]
		}
		if v == "" || strings.TrimSpace(v) != v || v == "dummy_value" || strings.ContainsAny(v, "\r\n\t") {
			return eval.Chat{}, errors.New("请设置有效的 " + item.key)
		}
		*item.dst = v
	}
	u, err := url.Parse(c.BaseURL)
	if err != nil || u.Scheme != "https" && u.Scheme != "http" || u.Hostname() == "" || u.User != nil ||
		strings.ContainsAny(c.BaseURL, " ?#") || strings.HasSuffix(u.Host, ":") {
		return eval.Chat{}, errors.New("DEFI_EVAL_BASE_URL 必须是 HTTP 或 HTTPS 基础地址")
	}
	if u.Port() != "" {
		if n, err := strconv.ParseUint(u.Port(), 10, 16); err != nil || n == 0 {
			return eval.Chat{}, errors.New("DEFI_EVAL_BASE_URL 端口无效")
		}
	}
	return c, nil
}
