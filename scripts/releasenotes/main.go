// Command releasenotes writes GitHub release notes grouped by target.
//
//	go run ./scripts/releasenotes -repo skycoin/skywire -tag v1.3.116 -previous v1.3.115
//
// It needs the gh CLI, which reads GITHUB_TOKEN.
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"sync"
)

func ghRun(args ...string) ([]byte, error) {
	out, err := exec.Command("gh", args...).Output() //nolint:gosec // fixed binary, arguments are flags and numbers
	if err != nil {
		return nil, fmt.Errorf("gh %v: %w", args, err)
	}
	return out, nil
}

func generatedBody(repo, tag, previous string) (string, error) {
	args := []string{"api", "repos/" + repo + "/releases/generate-notes", "-f", "tag_name=" + tag, "--jq", ".body"}
	if previous != "" {
		args = append(args, "-f", "previous_tag_name="+previous)
	}
	out, err := ghRun(args...)
	return string(out), err
}

func pullDetailFill(repo string, prs []pullRequest) error {
	var wg sync.WaitGroup
	sem := make(chan struct{}, 8)
	errs := make([]error, len(prs))
	for i := range prs {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			out, err := ghRun("pr", "view", fmt.Sprint(prs[i].Number), "--repo", repo, "--json", "labels,body")
			if err != nil {
				errs[i] = err
				return
			}
			var v struct {
				Body   string
				Labels []struct{ Name string }
			}
			if errs[i] = json.Unmarshal(out, &v); errs[i] != nil {
				return
			}
			prs[i].Body = v.Body
			for _, l := range v.Labels {
				prs[i].Labels = append(prs[i].Labels, l.Name)
			}
		}(i)
	}
	wg.Wait()
	for _, err := range errs {
		if err != nil {
			return err
		}
	}
	return nil
}

func main() {
	repo := flag.String("repo", os.Getenv("GITHUB_REPOSITORY"), "owner/name")
	tag := flag.String("tag", "", "the new tag")
	previous := flag.String("previous", "", "the previous tag, default chosen by GitHub")
	out := flag.String("out", "", "output file, default stdout")
	flag.Parse()
	if *repo == "" || *tag == "" {
		fmt.Fprintln(os.Stderr, "usage: releasenotes -repo owner/name -tag vX [-previous vY] [-out file]")
		os.Exit(2)
	}
	body, err := generatedBody(*repo, *tag, *previous)
	if err == nil {
		prs, footer := GeneratedParse(body)
		if err = pullDetailFill(*repo, prs); err == nil {
			notes := NotesRender(prs, footer)
			if *out == "" {
				fmt.Print(notes)
				return
			}
			if err = os.WriteFile(*out, []byte(notes), 0o600); err == nil {
				return
			}
		}
	}
	fmt.Fprintln(os.Stderr, "releasenotes:", err)
	os.Exit(1)
}
