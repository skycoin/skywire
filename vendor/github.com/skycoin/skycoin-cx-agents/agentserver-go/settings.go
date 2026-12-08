package agentserver

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"
)

// settings is a text file of "key value" lines, the form of the chain spec
// and the policy, so a person can read it and no JSON is kept on disk.
type settings struct {
	keys   []string
	values map[string]string
}

func settingsMake() *settings {
	return &settings{values: map[string]string{}}
}

func (s *settings) set(key, settingValue string) *settings {
	if strings.ContainsAny(settingValue, "\n\r") {
		settingValue = strings.NewReplacer("\n", " ", "\r", " ").Replace(settingValue)
	}
	if _, found := s.values[key]; !found {
		s.keys = append(s.keys, key)
	}
	s.values[key] = settingValue
	return s
}

func (s *settings) setInt(key string, settingValue int64) *settings {
	return s.set(key, strconv.FormatInt(settingValue, 10))
}

func (s *settings) setFloat(key string, settingValue float64) *settings {
	return s.set(key, strconv.FormatFloat(settingValue, 'f', -1, 64))
}

func (s *settings) setTime(key string, settingValue time.Time) *settings {
	if settingValue.IsZero() {
		return s.set(key, "")
	}
	return s.set(key, settingValue.UTC().Format(time.RFC3339Nano))
}

func (s *settings) getText(key string) string {
	return s.values[key]
}

func (s *settings) getInt(key string) int64 {
	settingValue, _ := strconv.ParseInt(s.values[key], 10, 64)
	return settingValue
}

func (s *settings) getFloat(key string) float64 {
	settingValue, _ := strconv.ParseFloat(s.values[key], 64)
	return settingValue
}

func (s *settings) getTime(key string) time.Time {
	settingValue, _ := time.Parse(time.RFC3339Nano, s.values[key])
	return settingValue
}

func (s *settings) bytes() []byte {
	var out bytes.Buffer
	for _, key := range s.keys {
		fmt.Fprintf(&out, "%s %s\n", key, s.values[key])
	}
	return out.Bytes()
}

// settingsWrite writes the file whole through a rename, so a reader never
// sees half of it.
func settingsWrite(path string, s *settings) error {
	return fileWriteAtomic(path, s.bytes())
}

func settingsRead(path string) (*settings, error) {
	content, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return settingsParse(content)
}

// settingsParse reads "key value" lines.
func settingsParse(content []byte) (*settings, error) {
	s := settingsMake()
	scanner := bufio.NewScanner(bytes.NewReader(content))
	scanner.Buffer(make([]byte, 64<<10), 16<<20)
	for scanner.Scan() {
		line := scanner.Text()
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		key, settingValue, _ := strings.Cut(line, " ")
		s.set(key, settingValue)
	}
	return s, scanner.Err()
}

// fileWriteAtomic writes content to path through a temporary file, readable
// only by the owner.
func fileWriteAtomic(path string, content []byte) error {
	temporary := path + ".new"
	if err := os.WriteFile(temporary, content, 0o600); err != nil {
		return err
	}
	return os.Rename(temporary, path)
}

func hashHex(content []byte) string {
	sum := sha256.Sum256(content)
	return hex.EncodeToString(sum[:])
}
