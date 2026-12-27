// Package clilog cmd/skywire-cli/commands/log/st.go c4-vis-cli
package clilog

import (
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/skycoin/skywire/pkg/cmdutil"

	"github.com/bitfield/script"
	"github.com/spf13/cobra"

	pterm "github.com/skycoin/skywire/cmd/skywire-cli/cliutil/pterm"

	"github.com/skycoin/skywire/pkg/cipher"
)

func init() {
	RootCmd.AddCommand(stCmd)
	stCmd.Flags().StringVarP(&pubKey, "pk", "p", "", "public key(s) to check ; comma separated")
	stCmd.Flags().StringVarP(&lcDir, "lcdir", "d", "", "path to surveys & transport bandwidth logging ")
	stCmd.Flags().BoolVarP(&hideErr, "noerr", "r", false, "hide error logging from output")
	stCmd.Flags().BoolVarP(&showUT, "ut", "u", false, "show uptime percentage for the past two days and current online status")
}

//nolint:errcheck
var stCmd = &cobra.Command{
	Use:   "st",
	Short: "Render collected surveys as a color tree",
	Long: `Render the surveys collected by ` + "`cli log`" + ` as a color-coded tree.

Walks the collection directory (--lcdir) and prints, per visor: health.json
(green if fetched within the hour, else red), node-info.json (with the reported
skywire_version), and any transport-bandwidth CSVs. With --ut it also shows each
visor's current online status + last-two-days uptime, read from /tmp/ut.json.`,
	Run: func(_ *cobra.Command, _ []string) {
		if pubKey != "" { //nolint:errcheck
			pks := strings.SplitSeq(pubKey, ",")
			for pk := range pks {
				var pK cipher.PubKey
				err := pK.Set(pk)
				if err != nil {
					cmdutil.Fatal(err)
				}
				pubKeys = append(pubKeys, pK)
			}
		}
		makeTree()
	},
}

// makeTree prints the collected logs and surveys as a tree.
//
//gocyclo:ignore
func makeTree() {
	utFileInfo, utFileInfoErr := os.Stat("/tmp/ut.json")
	utData, utDataErr := script.File("/tmp/ut.json").String()
	var tree pterm.TreeNode
	rootDir := lcDir
	dn, err := script.ListFiles(rootDir).String()
	if err != nil && !hideErr {
		errstring := "script.ListFiles(" + rootDir + ").String()"
		log.Printf("%v error: %v\n", errstring, err)
	}
	dirNodes, err := script.Echo(dn).Basename().Freq().Column(2).Slice()
	if err != nil && !hideErr {
		log.Printf("script.Echo(dn).Basename().Freq().Column(2).Slice() error: %v\n", err)
	}
	if len(pubKeys) > 0 {
		var checkTheseKeys string
		for _, k := range pubKeys {
			checkTheseKeys += k.String() + "\n"

		}
		dirNodes, err = script.Echo(strings.Join(dirNodes, "\n") + "\n" + checkTheseKeys).Freq().Match("2 ").Column(2).Slice()
		if err != nil && !hideErr {
			log.Printf("script.Echo(dirNodes+checkTheseKeys).Freq().Match(\"2 \").Column(2).Slice() error: %v\n", err)
		}
	}
	nodes1 := []pterm.TreeNode{}
	for _, dirNode := range dirNodes {
		children, err := script.ListFiles(rootDir + "/" + dirNode).String()
		if err != nil && !hideErr {
			errstring := fmt.Sprintf("script.ListFiles(\"%v\"/\"%v\").String()", rootDir, dirNode)
			log.Printf("%v error: %v\n", errstring, err)
		}
		var ks string
		if showUT {
			ks = fmt.Sprintf("uptime\n%s", children)
		} else {
			ks = children
		}
		kids, err := script.Echo(ks).Slice()
		if err != nil && !hideErr {
			log.Printf("script.Echo(ks).Slice()  error: %v\n", err)
		}
		nodes := []pterm.TreeNode{}
		for _, kid := range kids {
			var coloredFile string
			if kid == "uptime" {
				if utFileInfoErr != nil || utDataErr != nil {
					continue
				}
				pkUt, err := script.Echo(utData).JQ(".[] | select(.pk == \"" + dirNode + "\")  | {on, daily: (.daily  | with_entries(select(.key == (\"" + time.Now().UTC().Format("2006-01-02") + "\", \"" + time.Now().UTC().AddDate(0, 0, -1).Format("2006-01-02") + "\"))))}").String()
				if err != nil && !hideErr {
					log.Printf(" script.Echo(utData).JQ(\".[] | select(.pk == \""+dirNode+"\") | .daily | with_entries(select(.key == (\""+time.Now().UTC().Format("2006-01-02")+"\", \""+time.Now().UTC().AddDate(0, 0, -1).Format("2006-01-02")+"\")))\").String()  error: %v\n", err)
				}
				pkOnline, err := script.Echo(pkUt).JQ(".on").String()
				if err != nil && !hideErr {
					log.Printf("script.Echo(pkUt).JQ(\".on\").String()   error: %v\n", err)
				}
				if pkOnline == "true" || pkOnline == "true\n" {
					coloredFile = pterm.Green("uptime")
				} else {
					coloredFile = pterm.Red("uptime")
				}
				nodes = append(nodes, pterm.TreeNode{Text: fmt.Sprintf("%s     Age: %s %s", coloredFile, time.Since(utFileInfo.ModTime()).Truncate(time.Second).String(), strings.TrimSuffix(pkUt, "\n"))})
				continue
			}
			if filepath.Base(kid) == "health.json" {
				fileContents, _ := script.File(kid).String() //nolint:errcheck
				fileInfo, _ := os.Stat(kid)                  //nolint:errcheck
				if time.Since(fileInfo.ModTime()) < time.Hour {
					coloredFile = pterm.Green(filepath.Base(kid))
				} else {
					coloredFile = pterm.Red(filepath.Base(kid))
				}
				if filepath.Base(kid) == "health.json" {
					nodes = append(nodes, pterm.TreeNode{Text: fmt.Sprintf("%s     Age: %s %s", coloredFile, time.Since(fileInfo.ModTime()).Truncate(time.Second).String(), strings.TrimSuffix(fileContents, "\n"))})
				} //nolint:errcheck
				continue
			}
			if filepath.Base(kid) == "node-info.json" { //nolint:errcheck
				coloredFile = pterm.Blue(filepath.Base(kid))
				ver, err := script.File(kid).JQ(".skywire_version").String()
				if err != nil {
					ver = pterm.Red(strings.TrimSuffix(ver, "\n"))
					coloredFile = pterm.Red(filepath.Base(kid))
					nodes = append(nodes, pterm.TreeNode{Text: fmt.Sprintf("%s          %s", coloredFile, strings.TrimSuffix(ver, "\n"))})
				} else {
					nodes = append(nodes, pterm.TreeNode{Text: fmt.Sprintf("%s          %s", coloredFile, strings.TrimSuffix(ver, "\n"))})
				}
				continue
			}
			if filepath.Base(kid) != "." {
				nodes = append(nodes, pterm.TreeNode{Text: pterm.Yellow(filepath.Base(kid))})
			}
		}
		nodes1 = append(nodes1, pterm.TreeNode{Text: pterm.Cyan(dirNode), Children: nodes})
	}
	tree = pterm.TreeNode{Text: pterm.Cyan("Index"), Children: nodes1}
	pterm.DefaultTree.WithRoot(tree).Render() //nolint:errcheck,gosec
}
