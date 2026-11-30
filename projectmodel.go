package main

import (
	"encoding/xml"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

type MavenDependency struct {
	GroupId    string `json:"groupId"`
	ArtifactId string `json:"artifactId"`
	Version    string `json:"version"`
	Scope      string `json:"scope"`
}

type MavenProject struct {
	GroupId      string            `json:"groupId"`
	ArtifactId   string            `json:"artifactId"`
	Version      string            `json:"version"`
	Packaging    string            `json:"packaging"`
	Dependencies []MavenDependency `json:"dependencies"`
	Modules      []string          `json:"modules"`
	SourceRoots  []string          `json:"sourceRoots"`
	IsMaven      bool              `json:"isMaven"`
}

type pomXML struct {
	XMLName      xml.Name `xml:"project"`
	GroupID      string   `xml:"groupId"`
	ArtifactID   string   `xml:"artifactId"`
	Version      string   `xml:"version"`
	Packaging    string   `xml:"packaging"`
	Parent       struct {
		GroupID    string `xml:"groupId"`
		ArtifactID string `xml:"artifactId"`
		Version    string `xml:"version"`
	} `xml:"parent"`
	Dependencies struct {
		Dependency []struct {
			GroupID    string `xml:"groupId"`
			ArtifactID string `xml:"artifactId"`
			Version    string `xml:"version"`
			Scope      string `xml:"scope"`
		} `xml:"dependency"`
	} `xml:"dependencies"`
	Modules struct {
		Module []string `xml:"module"`
	} `xml:"modules"`
}

func (s *IDEService) ParseMavenProject(root string) (MavenProject, error) {
	res := MavenProject{IsMaven: false}
	pomPath := filepath.Join(root, "pom.xml")
	data, err := os.ReadFile(pomPath)
	if err != nil {
		return res, err
	}
	var p pomXML
	if err := xml.Unmarshal(data, &p); err != nil {
		return res, err
	}
	res.IsMaven = true
	res.GroupId = p.GroupID
	if res.GroupId == "" {
		res.GroupId = p.Parent.GroupID
	}
	res.ArtifactId = p.ArtifactID
	res.Version = p.Version
	if res.Version == "" {
		res.Version = p.Parent.Version
	}
	res.Packaging = p.Packaging
	if res.Packaging == "" {
		res.Packaging = "jar"
	}
	for _, d := range p.Dependencies.Dependency {
		res.Dependencies = append(res.Dependencies, MavenDependency{
			GroupId:    d.GroupID,
			ArtifactId: d.ArtifactID,
			Version:    d.Version,
			Scope:      d.Scope,
		})
	}
	res.Modules = p.Modules.Module
	// source roots
	candidates := []string{"src/main/java", "src/main/resources", "src/main/kotlin", "src/test/java", "src/test/resources"}
	for _, c := range candidates {
		if info, err := os.Stat(filepath.Join(root, c)); err == nil && info.IsDir() {
			res.SourceRoots = append(res.SourceRoots, c)
		}
	}
	// child modules
	if len(res.Modules) == 0 {
		// discover subdirs with pom.xml
		entries, _ := os.ReadDir(root)
		for _, e := range entries {
			if !e.IsDir() {
				continue
			}
			if _, err := os.Stat(filepath.Join(root, e.Name(), "pom.xml")); err == nil {
				res.Modules = append(res.Modules, e.Name())
			}
		}
	}
	return res, nil
}

type GradleProject struct {
	IsGradle     bool     `json:"isGradle"`
	Plugins      []string `json:"plugins"`
	Dependencies []string `json:"dependencies"`
	Modules      []string `json:"modules"`
	SourceRoots  []string `json:"sourceRoots"`
}

func (s *IDEService) ParseGradleProject(root string) (GradleProject, error) {
	res := GradleProject{IsGradle: false}
	gradlePath := filepath.Join(root, "build.gradle")
	if _, err := os.Stat(gradlePath); err != nil {
		gradlePath = filepath.Join(root, "build.gradle.kts")
		if _, err := os.Stat(gradlePath); err != nil {
			return res, fmt.Errorf("no build.gradle found")
		}
	}
	data, err := os.ReadFile(gradlePath)
	if err != nil {
		return res, err
	}
	res.IsGradle = true
	text := string(data)
	// plugins
	rePlugin := regexp.MustCompile(`(?:id|apply plugin:)\s*['"]([^'"]+)['"]`)
	for _, m := range rePlugin.FindAllStringSubmatch(text, -1) {
		res.Plugins = append(res.Plugins, m[1])
	}
	// dependencies (implementation/api/compile etc.)
	reDep := regexp.MustCompile(`(?:implementation|api|compile|runtimeOnly|testImplementation|compileOnly)\s*[\(]?\s*['"]([^'"]+)['"]`)
	for _, m := range reDep.FindAllStringSubmatch(text, -1) {
		res.Dependencies = append(res.Dependencies, m[1])
	}
	// modules from settings.gradle
	settings := filepath.Join(root, "settings.gradle")
	if b, err := os.ReadFile(settings); err == nil {
		reMod := regexp.MustCompile(`include\s*['"]([^'"]+)['"]`)
		for _, m := range reMod.FindAllStringSubmatch(string(b), -1) {
			res.Modules = append(res.Modules, strings.TrimPrefix(m[1], ":"))
		}
	}
	settingsKts := filepath.Join(root, "settings.gradle.kts")
	if b, err := os.ReadFile(settingsKts); err == nil {
		reMod := regexp.MustCompile(`include\s*\(\s*"([^"]+)"\s*\)`)
		for _, m := range reMod.FindAllStringSubmatch(string(b), -1) {
			res.Modules = append(res.Modules, strings.TrimPrefix(m[1], ":"))
		}
	}
	candidates := []string{"src/main/java", "src/main/resources", "src/main/kotlin", "src/test/java"}
	for _, c := range candidates {
		if info, err := os.Stat(filepath.Join(root, c)); err == nil && info.IsDir() {
			res.SourceRoots = append(res.SourceRoots, c)
		}
	}
	return res, nil
}

func (s *IDEService) DetectProjectType(root string) string {
	if _, err := os.Stat(filepath.Join(root, "pom.xml")); err == nil {
		return "maven"
	}
	if _, err := os.Stat(filepath.Join(root, "build.gradle")); err == nil {
		return "gradle"
	}
	if _, err := os.Stat(filepath.Join(root, "build.gradle.kts")); err == nil {
		return "gradle"
	}
	return "unknown"
}
