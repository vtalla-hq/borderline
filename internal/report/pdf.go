package report

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/vtalla-hq/borderline/internal/model"
)

// BrowserVariable names the browser that prints the PDF, if it is not found by itself.
const BrowserVariable = "BORDERLINE_BROWSER"

const pdfTimeout = time.Minute

// PDF prints the HTML page with a Chromium-based browser that is already installed. That
// keeps one layout for both formats and adds no dependency.
func PDF(r model.Report, w io.Writer) error {
	browser, err := findBrowser()
	if err != nil {
		return err
	}
	dir, err := os.MkdirTemp("", "borderline-pdf-")
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(dir) }()
	in, out := filepath.Join(dir, "report.html"), filepath.Join(dir, "report.pdf")
	f, err := os.OpenFile(in, os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0o600) //nolint:gosec // inside our own directory
	if err != nil {
		return err
	}
	if err := errors.Join(HTML(r, f), f.Close()); err != nil {
		return err
	}

	ctx, cancel := context.WithTimeout(context.Background(), pdfTimeout)
	defer cancel()
	address := url.URL{Scheme: "file", Path: "/" + strings.TrimPrefix(filepath.ToSlash(in), "/")}
	cmd := exec.CommandContext(ctx, browser, //nolint:gosec // the user picks the browser
		"--headless", "--disable-gpu", "--no-first-run", "--disable-extensions", "--disable-background-networking",
		"--host-resolver-rules=MAP * ~NOTFOUND", // the page needs no network, so it gets none
		"--user-data-dir="+filepath.Join(dir, "profile"),
		"--no-pdf-header-footer", "--print-to-pdf="+out, address.String())
	cmd.WaitDelay = 5 * time.Second
	log, runErr := cmd.CombinedOutput()
	pdf, err := os.ReadFile(out) //nolint:gosec // inside our own directory
	if err != nil || runErr != nil || len(pdf) == 0 {
		return fmt.Errorf("%s did not print the PDF: %w\n%s", browser, errors.Join(runErr, err), log)
	}
	_, err = w.Write(pdf)
	return err
}

func findBrowser() (string, error) {
	if name := os.Getenv(BrowserVariable); name != "" {
		path, err := exec.LookPath(name)
		if err != nil {
			return "", fmt.Errorf("%s: %w", BrowserVariable, err)
		}
		return path, nil
	}
	names := []string{"chromium", "chromium-browser", "google-chrome", "google-chrome-stable", "chrome", "microsoft-edge", "msedge",
		"/Applications/Google Chrome.app/Contents/MacOS/Google Chrome"}
	for _, base := range []string{os.Getenv("ProgramFiles"), os.Getenv("ProgramFiles(x86)")} {
		if base != "" {
			names = append(names, filepath.Join(base, "Google", "Chrome", "Application", "chrome.exe"),
				filepath.Join(base, "Microsoft", "Edge", "Application", "msedge.exe"))
		}
	}
	for _, name := range names {
		if path, err := exec.LookPath(name); err == nil {
			return path, nil
		}
	}
	return "", errors.New("no Chromium-based browser found to make the PDF. Set " + BrowserVariable +
		" to one, or use --format html and print the page from any browser")
}
