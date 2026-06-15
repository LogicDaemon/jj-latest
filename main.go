package main

import (
	"archive/tar"
	"compress/gzip"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"syscall"
	"time"

	"golang.org/x/term"
)

func isTTY() bool {
	stat, err := os.Stdout.Stat()
	if err != nil {
		return false
	}
	return (stat.Mode() & os.ModeCharDevice) != 0
}

func getTerminalWidth() int {
	width, _, err := term.GetSize(int(os.Stdout.Fd()))
	if err != nil {
		return 80 // fallback
	}
	return width
}

type progressReader struct {
	reader   io.Reader
	total    int64
	read     int64
	isTTY    bool
	barWidth int
}

func newProgressReader(r io.Reader, total int64, isTTY bool, termWidth int) *progressReader {
	barWidth := int(float64(termWidth) * 0.6)
	if barWidth < 10 {
		barWidth = 10
	}
	return &progressReader{
		reader:   r,
		total:    total,
		isTTY:    isTTY,
		barWidth: barWidth,
	}
}

func (pr *progressReader) Read(p []byte) (int, error) {
	n, err := pr.reader.Read(p)
	pr.read += int64(n)
	if pr.isTTY && pr.total > 0 {
		pr.render()
	}
	return n, err
}

func (pr *progressReader) render() {
	percent := float64(pr.read) / float64(pr.total)
	filled := int(percent * float64(pr.barWidth))
	if filled > pr.barWidth {
		filled = pr.barWidth
	}
	bar := strings.Repeat("█", filled) + strings.Repeat("░", pr.barWidth-filled)
	fmt.Fprintf(os.Stderr, "\r[%s] %3.0f%% %s", bar, percent*100, formatBytes(pr.read)+"/"+formatBytes(pr.total))
}

func formatBytes(b int64) string {
	const unit = 1024
	if b < unit {
		return fmt.Sprintf("%dB", b)
	}
	div, exp := int64(unit), 0
	for n := b / unit; n >= unit; n /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f%sB", float64(b)/float64(div), string("KMGTPE"[exp]))
}

type GitHubRelease struct {
	TagName string `json:"tag_name"`
	Assets  []struct {
		Name               string `json:"name"`
		BrowserDownloadURL string `json:"browser_download_url"`
	} `json:"assets"`
}

func main() {
	var jjLatestDir string

	homeDir, err := os.UserHomeDir()
	if err == nil {
		jjLatestDir = filepath.Join(homeDir, ".local", "jj-latest")
	} else {
		exePath, execErr := os.Executable()
		if execErr != nil {
			fmt.Fprintf(os.Stderr, "Error getting home directory (%v) and executable path (%v)\n", err, execErr)
			os.Exit(1)
		}
		jjLatestDir = filepath.Join(filepath.Dir(exePath), "jj-latest")
	}

	// Ensure target directory exists
	if err := os.MkdirAll(jjLatestDir, 0755); err != nil {
		fmt.Fprintf(os.Stderr, "Error creating directory: %v\n", err)
		os.Exit(1)
	}

	// 1. Check for latest release
	checkForUpdates(jjLatestDir)

	runExisting(jjLatestDir)
}

func checkForUpdates(jjLatestDir string) {
	jsonPath := jjLatestDir + ".json"
	if stat, err := os.Stat(jsonPath); err == nil {
		if time.Since(stat.ModTime()) < 12*time.Hour {
			return
		}
	}

	release, releaseBody, err := getLatestRelease()
	if err != nil {
		log.Printf("Error fetching latest release: %v\n", err)
		runExisting(jjLatestDir)
	}

	// Find the correct asset
	var arch string
	switch runtime.GOARCH {
	case "amd64":
		arch = "x86_64"
	case "arm64":
		arch = "aarch64"
	default:
		fmt.Fprintf(os.Stderr, "Unsupported architecture: %s\n", runtime.GOARCH)
		panic("Unsupported architecture")
	}
	// jj-v0.42.0-x86_64-unknown-linux-musl.tar.gz
	targetPattern := fmt.Sprintf("^jj-.*-%s-unknown-linux-musl\\.tar\\.gz$", arch)
	pattern := regexp.MustCompile(targetPattern)
	var downloadURL string
	for _, asset := range release.Assets {
		if pattern.MatchString(asset.Name) {
			downloadURL = asset.BrowserDownloadURL
			break
		}
	}

	if downloadURL == "" {
		fmt.Fprintf(os.Stderr, "Could not find asset matching %s\n", targetPattern)
		runExisting(jjLatestDir)
	}

	latestTag := release.TagName

	// 2. Check if we need to update
	needsUpdate := true
	if _, err := os.Stat(jjLatestDir); err == nil {
		currentTag, err := getCurrentVersion(jjLatestDir)
		if err == nil {
			if !isNewer(latestTag, currentTag) {
				needsUpdate = false
			}
		}
	}

	if needsUpdate {
		fmt.Fprintf(os.Stderr, "Updating jj to %s...\n", latestTag)
		if err := downloadTarGzPrebuilt(downloadURL, jjLatestDir); err != nil {
			fmt.Fprintf(os.Stderr, "Error downloading: %v\n", err)
			runExisting(jjLatestDir)
		}
		// Save release JSON after successful download
		if err := os.WriteFile(jsonPath, releaseBody, 0644); err != nil {
			fmt.Fprintf(os.Stderr, "Warning: could not save release info: %v\n", err)
		}
	} else {
		now := time.Now()
		os.Chtimes(jsonPath, now, now)
	}
}

func getLatestRelease() (*GitHubRelease, []byte, error) {
	resp, err := http.Get("https://api.github.com/repos/jj-vcs/jj/releases/latest")
	if err != nil {
		return nil, nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		msg := fmt.Sprintf("GitHub API returned status: %s", resp.Status)
		if len(body) > 0 {
			msg += fmt.Sprintf(" (%s)", strings.TrimSpace(string(body)))
		}
		return nil, nil, fmt.Errorf("%s", msg)
	}

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, nil, err
	}

	var release GitHubRelease
	if err := json.Unmarshal(body, &release); err != nil {
		return nil, nil, err
	}

	return &release, body, nil
}

func getCurrentVersion(jjDir string) (string, error) {
	cmd := exec.Command(filepath.Join(jjDir, "jj"), "--version")
	output, err := cmd.Output()
	if err != nil {
		return "", err
	}
	line := string(output)
	parts := strings.Fields(line)
	if len(parts) < 2 {
		return "", fmt.Errorf("unexpected version output: %s", line)
	}
	// Usually "jj 1.2.3"
	return parts[len(parts)-1], nil
}

// isNewer compares two version strings.
// This is a very basic implementation.
func isNewer(latest, current string) bool {
	l := strings.TrimPrefix(latest, "v")
	c := strings.TrimPrefix(current, "v")

	// Simple comparison for x.y.z
	// For a real tool, use a proper semver library.
	return l != c
}

func downloadTarGzPrebuilt(url, dest string) error {
	resp, err := http.Get(url)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("unexpected status code: %d", resp.StatusCode)
	}

	return extractTarGz(resp.Body, dest)
}

func extractTarGz(r io.Reader, destDir string) error {
	gzr, err := gzip.NewReader(r)
	if err != nil {
		return err
	}
	defer gzr.Close()

	tr := tar.NewReader(gzr)

	for {
		header, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}

		// Skip top-level directory or file name
		parts := strings.Split(filepath.ToSlash(header.Name), "/")
		if len(parts) <= 1 && header.Typeflag == tar.TypeDir {
			continue
		}

		var relPath string
		if len(parts) > 1 {
			relPath = filepath.Join(parts[1:]...)
		} else {
			relPath = parts[0] // Fallback if no top-level directory
		}

		target := filepath.Join(destDir, relPath)

		if header.Typeflag == tar.TypeDir {
			if err := os.MkdirAll(target, 0755); err != nil {
				return err
			}
			continue
		}

		tmpDir := filepath.Dir(target)
		if err := os.MkdirAll(tmpDir, 0755); err != nil {
			return err
		}

		tmpFile, err := os.CreateTemp(tmpDir, ".jj-*.tmp")
		if err != nil {
			return err
		}
		tmpName := tmpFile.Name()

		if _, err := io.Copy(tmpFile, tr); err != nil {
			tmpFile.Close()
			os.Remove(tmpName)
			return err
		}
		if err := tmpFile.Chmod(os.FileMode(header.Mode)); err != nil {
			tmpFile.Close()
			os.Remove(tmpName)
			return err
		}
		if err := tmpFile.Close(); err != nil {
			os.Remove(tmpName)
			return err
		}
		if err := os.Rename(tmpName, target); err != nil {
			os.Remove(tmpName)
			return err
		}
	}

	return nil
}

func runExisting(jjDir string) {
	jjExe := filepath.Join(jjDir, "jj")
	// syscall.Exec requires the full argument list, where argv[0] is the program name.
	args := append([]string{"jj"}, os.Args[1:]...)
	if err := syscall.Exec(jjExe, args, os.Environ()); err != nil {
		log.Printf("Failed to exec %s: %v\n", jjExe, err)
		os.Exit(1)
	}
	panic("unreachable: syscall.Exec replaces the current process")
}
