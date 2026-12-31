package hostmcp

import (
	"context"
	"errors"
	"net/http"
	"os"
	"strconv"
	"time"

	"github.com/adrianliechti/wingman-agent/pkg/httpclient"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const (
	stdioArg = "__wingman-host-mcp"
	portEnv  = "WINGMAN_HOST_MCP_PORT"
	tokenEnv = "WINGMAN_HOST_MCP_TOKEN"
)

// Stdio-only agents launch this same executable, including the desktop
// executable. Exit before the CLI or the window starts. The token stays out
// of the command line, the URL, and diagnostic output.
func init() {
	if len(os.Args) == 2 && os.Args[1] == stdioArg {
		if runStdio() != nil {
			os.Exit(1)
		}
		os.Exit(0)
	}
}

func runStdio() error {
	port, err := strconv.ParseUint(os.Getenv(portEnv), 10, 16)
	token := os.Getenv(tokenEnv)
	if err != nil || port == 0 || token == "" {
		return errors.New("missing Wingman host")
	}
	endpoint := "http://127.0.0.1:" + strconv.Itoa(int(port)) + "/mcp"
	httpClient, err := httpclient.WithOriginHeaders(&http.Client{
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}, endpoint, map[string]string{"Authorization": "Bearer " + token})
	if err != nil {
		return err
	}
	setup, cancel := context.WithTimeout(context.Background(), 6*time.Second)
	defer cancel()
	info := &mcp.Implementation{Name: Name, Version: "1"}
	client := mcp.NewClient(info, nil)
	session, err := client.Connect(setup, &mcp.StreamableClientTransport{Endpoint: endpoint, HTTPClient: httpClient}, nil)
	if err != nil {
		return err
	}
	defer session.Close()
	server := mcp.NewServer(info, nil)
	for def, err := range session.Tools(setup, nil) {
		if err != nil {
			return err
		}
		server.AddTool(def, func(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			return session.CallTool(ctx, &mcp.CallToolParams{Name: def.Name, Arguments: req.Params.Arguments})
		})
	}
	cancel()
	return server.Run(context.Background(), &mcp.StdioTransport{})
}
