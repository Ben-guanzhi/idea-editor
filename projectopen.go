package main

import (
	"github.com/wailsapp/wails/v3/pkg/application"
)

func (s *IDEService) OpenProjectDialog() (string, error) {
	app := application.Get()
	if app == nil {
		return "", nil
	}
	path, err := app.Dialog.OpenFile().
		CanChooseDirectories(true).
		CanChooseFiles(false).
		SetTitle("Open Project").
		PromptForSingleSelection()
	if err != nil {
		return "", err
	}
	return path, nil
}
