package sysutil

import (
	"errors"
	"os/exec"
	"strings"
)

// SystemService provides portable OS desktop utilities (open URL/file, clipboard).
type SystemService struct{}

func NewSystemService() *SystemService {
	return &SystemService{}
}

func (s *SystemService) OpenURL(target string) error {
	t := strings.TrimSpace(target)
	if t == "" || strings.HasPrefix(t, "-") {
		return errors.New("invalid open target")
	}
	for _, bin := range []string{"xdg-open", "gio", "open"} {
		path, err := exec.LookPath(bin)
		if err != nil {
			continue
		}
		var args []string
		if bin == "gio" {
			args = []string{"open", t}
		} else {
			args = []string{t}
		}
		return exec.Command(path, args...).Start()
	}
	return errors.New("no URL opener available (xdg-open/gio/open)")
}

func (s *SystemService) CopyClipboard(text string) error {
	candidates := [][]string{
		{"wl-copy"},
		{"xclip", "-selection", "clipboard"},
		{"xsel", "--clipboard", "--input"},
		{"pbcopy"},
	}
	for _, spec := range candidates {
		path, err := exec.LookPath(spec[0])
		if err != nil {
			continue
		}
		cmd := exec.Command(path, spec[1:]...)
		cmd.Stdin = strings.NewReader(text)
		if err := cmd.Run(); err == nil {
			return nil
		}
	}
	return errors.New("no clipboard utility available (wl-copy/xclip/xsel/pbcopy)")
}
