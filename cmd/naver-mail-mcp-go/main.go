// naver-mail-mcp-go is a stdio MCP server for Naver Mail.
package main

import (
	"fmt"
	"os"

	"github.com/Kai-Leee/naver-mail-mcp-go/internal/server"
)

func main() {
	if err := server.Run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
