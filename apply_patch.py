#!/usr/bin/env python3
import sys

try:
    with open('ideservice.go', 'r') as f:
        content = f.read()
    
    # Replace GitStage function
    old_stage = """func (s *IDEService) GitStage(repo string, paths []string) error {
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
    
    new_stage = """func (s *IDEService) GitStage(repo string, paths []string) error {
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
    
    if old_stage in content:
        content = content.replace(old_stage, new_stage)
        print("GitStage replaced")
    else:
        print("GitStage pattern not found")
        sys.exit(1)
    
    # Add GitStageFile and GitUnstageFile after GitStage
    # Find GitUnstage and insert before it
    insert_marker = "func (s *IDEService) GitUnstage(repo string, paths []string) error {"
    insert_pos = content.find(insert_marker)
    
    if insert_pos > 0:
        new_functions = """
func (s *IDEService) GitStageFile(repo string, path string) error {
\t_, errb, err := runGit(repo, "add", path)
\tif err != nil {
\t\treturn fmt.Errorf("%s: %w", strings.TrimSpace(errb), err)
\t}
\treturn nil
}

func (s *IDEService) GitUnstageFile(repo string, path string) error {
\t_, errb, err := runGit(repo, "reset", "HEAD", "--", path)
\tif err != nil {
\t\treturn fmt.Errorf("%s: %w", strings.TrimSpace(errb), err)
\t}
\treturn nil
}"""
        
        # Insert before GitUnstage
        content = content[:insert_pos] + new_functions + content[insert_pos:]
        print("GitStageFile and GitUnstageFile added")
    else:
        print("Could not find GitUnstage position")
        sys.exit(1)
    
    with open('ideservice.go', 'w') as f:
        f.write(content)
    
    print("Patch applied successfully")
    
except Exception as e:
    print(f"Error: {e}")
    sys.exit(1)