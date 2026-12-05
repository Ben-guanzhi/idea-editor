package main

import (
	"bufio"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

type SearchMatch struct {
	File    string `json:"file"`
	Line    int    `json:"line"`
	Column  int    `json:"column"`
	Preview string `json:"preview"`
}

type SearchResult struct {
	Matches   []SearchMatch `json:"matches"`
	Total     int           `json:"total"`
	Truncated bool          `json:"truncated"`
}

func (s *IDEService) SearchText(root, query string, caseSensitive, useRegex bool, fileGlob string, maxResults int) (SearchResult, error) {
	res := SearchResult{Matches: []SearchMatch{}}
	if maxResults <= 0 {
		maxResults = 200
	}
	if query == "" {
		return res, nil
	}
	var re *regexp.Regexp
	var err error
	pattern := query
	if !useRegex {
		pattern = regexp.QuoteMeta(pattern)
	}
	flags := ""
	if !caseSensitive {
		flags = "(?i)"
	}
	re, err = regexp.Compile(flags + pattern)
	if err != nil {
		return res, err
	}
	skipDirs := map[string]bool{"node_modules": true, "target": true, ".git": true, "dist": true, "build": true, ".idea": true}
	_ = filepath.Walk(root, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return nil
		}
		if info.IsDir() {
			if skipDirs[info.Name()] {
				return filepath.SkipDir
			}
			return nil
		}
		if fileGlob != "" {
			matched, _ := filepath.Match(fileGlob, info.Name())
			if !matched {
				return nil
			}
		}
		// skip binary/large
		if info.Size() > 2*1024*1024 {
			return nil
		}
		f, err := os.Open(path)
		if err != nil {
			return nil
		}
		defer f.Close()
		scanner := bufio.NewScanner(f)
		scanner.Buffer(make([]byte, 1024*1024), 1024*1024)
		lineNo := 0
		for scanner.Scan() {
			lineNo++
			line := scanner.Text()
			loc := re.FindStringIndex(line)
			if loc == nil {
				continue
			}
			if len(res.Matches) >= maxResults {
				res.Truncated = true
				return fmt.Errorf("stop")
			}
			preview := line
			if len(preview) > 200 {
				preview = preview[:200]
			}
			res.Matches = append(res.Matches, SearchMatch{
				File:    path,
				Line:    lineNo,
				Column:  loc[0] + 1,
				Preview: strings.TrimSpace(preview),
			})
		}
		return nil
	})
	// ignore stop error
	res.Total = len(res.Matches)
	return res, nil
}
