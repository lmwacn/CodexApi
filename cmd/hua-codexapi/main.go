package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
)

const help = `用法
  hua-codexapi keys
  hua-codexapi usage [-k KEY]
  hua-codexapi req [-k KEY] [-n LIMIT] [-before ID]

环境变量
  CODEX_API_BASE_URL  服务地址，默认 http://127.0.0.1:8080
  CODEX_ADMIN_TOKEN   管理员 token
`

func main() {
	if err := run(os.Args[1:], os.Getenv, os.Stdout, os.Stderr); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(args []string, getenv func(string) string, stdout, stderr io.Writer) error {
	if len(args) == 0 || args[0] == "-h" || args[0] == "--help" || args[0] == "help" {
		_, err := io.WriteString(stdout, help)
		return err
	}

	command := args[0]
	if command == "requests" {
		command = "req"
	}
	flags := flag.NewFlagSet(command, flag.ContinueOnError)
	flags.SetOutput(stderr)
	flags.Usage = func() { _, _ = io.WriteString(stderr, help) }
	var key string
	var limit int
	var before int64
	path := "/v1/admin/"
	switch command {
	case "keys":
		path += "keys"
		if len(args) > 1 && args[1] == "list" {
			args = args[1:]
		}
	case "usage", "req":
		flags.StringVar(&key, "k", "", "按 Key ID 筛选")
		flags.StringVar(&key, "key", "", "按 Key ID 筛选")
		if command == "req" {
			path += "requests"
			flags.IntVar(&limit, "n", 20, "每页请求数，范围 1 到 50")
			flags.IntVar(&limit, "limit", 20, "每页请求数，范围 1 到 50")
			flags.Int64Var(&before, "before", 0, "下一页游标")
		} else {
			path += "usage"
		}
	default:
		return fmt.Errorf("未知命令 %q，请运行 hua-codexapi --help", command)
	}
	if err := flags.Parse(args[1:]); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if flags.NArg() != 0 {
		return errors.New("命令包含多余参数，请运行 hua-codexapi --help")
	}

	query := url.Values{}
	if key != "" {
		query.Set("key_id", key)
	}
	if command == "req" {
		if limit < 1 || limit > 50 || before < 0 {
			return errors.New("每页请求数需要在 1 到 50 之间，分页游标不能为负数")
		}
		query.Set("limit", strconv.Itoa(limit))
		if before > 0 {
			query.Set("before", strconv.FormatInt(before, 10))
		}
	}
	return queryAdmin(getenv("CODEX_API_BASE_URL"), getenv("CODEX_ADMIN_TOKEN"), path, query, stdout)
}

func queryAdmin(base, token, path string, query url.Values, stdout io.Writer) error {
	if token == "" || strings.ContainsAny(token, " \t\r\n") {
		return errors.New("请设置有效的 CODEX_ADMIN_TOKEN")
	}
	if base == "" {
		base = "http://127.0.0.1:8080"
	}
	address, err := url.Parse(base)
	if err != nil || address.Hostname() == "" || address.User != nil || address.RawQuery != "" || address.ForceQuery || address.Fragment != "" {
		return errors.New("CODEX_API_BASE_URL 无效")
	}
	if address.Scheme != "https" {
		ip, _ := netip.ParseAddr(address.Hostname())
		if address.Scheme != "http" || !ip.IsLoopback() {
			return errors.New("远程管理接口需要使用 HTTPS，HTTP 仅支持回环 IP")
		}
	}
	address = address.JoinPath(path)
	address.RawQuery = query.Encode()
	request, err := http.NewRequest(http.MethodGet, address.String(), nil)
	if err != nil {
		return err
	}
	request.Header.Set("Authorization", "Bearer "+token)
	client := &http.Client{
		Timeout: 15 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	response, err := client.Do(request)
	if err != nil {
		return fmt.Errorf("连接管理 API 失败: %w", err)
	}
	defer response.Body.Close()
	switch response.StatusCode {
	case http.StatusUnauthorized:
		return errors.New("HTTP 401，管理员 token 无效")
	case http.StatusNotFound:
		return errors.New("HTTP 404，检查服务地址和管理 API 是否已启用")
	case http.StatusOK:
	default:
		return fmt.Errorf("管理 API 返回 HTTP %d", response.StatusCode)
	}
	const maxResponse = 4 << 20
	raw, err := io.ReadAll(io.LimitReader(response.Body, maxResponse+1))
	if err != nil {
		return err
	}
	if len(raw) > maxResponse {
		return errors.New("管理 API 响应超过 4 MiB")
	}
	var formatted bytes.Buffer
	if err := json.Indent(&formatted, bytes.TrimSpace(raw), "", "  "); err != nil {
		return errors.New("管理 API 响应不是有效的 JSON")
	}
	formatted.WriteByte('\n')
	_, err = formatted.WriteTo(stdout)
	return err
}
