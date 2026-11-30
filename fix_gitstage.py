#!/usr/bin/env python3
import sys

with open('ideservice.go', 'r') as f:
    content = f.read()

old = """func (s *IDEService) GitStage(repo string, paths []string) error {
\targs := append([]string{"add"}, paths...)
\tif len(paths) == 0 {
\t\targs = []string{"add", "-A"}
\t}
\t_, errb, err := runGit(repo, args...)
\tif err != nil {
\t\treturn fmt.Errorf("%s: %w", strings.TrimSpace(errb), err)
\t}
\treturn nil
}"""

new = """func (s *IDEService) GitStage(repo string, paths []string) error {
\tif len(paths) > 0 {
\t\t// Stage specific files only (git add <paths>)
\t\targs := []string{"add"}
\t\targs = append(args, paths...)
\t} else {
\t\t// Stage all (git add -A), maintain backward compatibility
\t\targs := []string{"add", "-A"}
\t}
\t_, errb, err := runGit(repo, args...)
\tif err != nil {
\t\treturn fmt.Errorf("%s: %w", strings.TrimSpace(errb), err)
\t}
\treturn nil
}"""

if old in content:
    content = content.replace(old, new)
    with open('ideservice.go', 'w') as f:
        f.write(content)
    print('Replaced successfully')
else:
    print('Old pattern not found')
    # Debug: show what's around line 167
    lines = content.split('\n')
    for i in range(165, 175):
        if i < len(lines):
            print(f'{i+1}: {lines[i]}')