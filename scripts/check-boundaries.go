// Check indirect dependencies as well as direct imports of protocol packages.
package main

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
)

func main() {
	if err := check(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func check() error {
	cmd := exec.Command("go", "list", "-json", "./...")
	cmd.Stderr = os.Stderr
	output, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	decoder := json.NewDecoder(output)
	failed := false
	for {
		var pkg struct {
			ImportPath string
			Deps       []string
		}
		err := decoder.Decode(&pkg)
		if err == io.EOF {
			break
		}
		if err != nil {
			output.Close()
			_ = cmd.Wait()
			return err
		}
		domain, _, _ := strings.Cut(strings.TrimPrefix(pkg.ImportPath, "app/"), "/")
		switch domain {
		case "nntp", "spotnet", "bbcode", "categories", "newznab":
			for _, dep := range pkg.Deps {
				if strings.HasPrefix(dep+"/", "go.laravel.com/") || strings.HasPrefix(dep+"/", "app/models/") {
					fmt.Fprintf(os.Stderr, "%s depends on %s\n", pkg.ImportPath, dep)
					failed = true
				}
			}
		}
	}
	if err := cmd.Wait(); err != nil {
		return err
	}
	if failed {
		return fmt.Errorf("protocol packages must be independent of Laravel and models")
	}
	return nil
}
