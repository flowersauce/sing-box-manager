//go:build linux

package main

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/flowersauce/sing-box-manager/internal/i18n"
	"github.com/flowersauce/sing-box-manager/internal/unitsetup"
	"golang.org/x/term"
)

func (o *configOptions) importSource(ctx context.Context, opt options, source string, names []string) (string, []byte, error) {
	if o.remote && source != "" {
		return "", nil, errors.New(i18n.T("remote.positional"))
	}
	promptName := source == "" && o.name == "" && opt.interactive()
	scheme, _, hasScheme := strings.Cut(source, "://")
	remote := o.remote || hasScheme && !strings.Contains(scheme, "/")
	if source == "" && !remote && opt.interactive() {
		var err error
		source, err = promptProfileSource(opt, "")
		if err != nil {
			return "", nil, err
		}
		remote = strings.HasPrefix(source, "https://") || strings.HasPrefix(source, "http://")
	}
	name := o.name
	var err error
	if remote {
		if source == "" {
			source, err = readDownloadLink(opt)
			if err != nil {
				return "", nil, err
			}
		}
		source = strings.TrimSpace(source)
		if err := validateLink(source); err != nil {
			return "", nil, err
		}
		u, _ := url.Parse(source)
		if name == "" {
			name = u.Hostname()
			if unitsetup.ValidateProfileName(name) != nil {
				name = "remote"
			}
		}
	} else {
		if source == "" {
			return "", nil, errors.New(i18n.T("profile.import.input"))
		}
		source, err = localProfileSource(source)
		if err != nil {
			return "", nil, err
		}
		if name == "" {
			name = strings.TrimSuffix(filepath.Base(source), ".json")
		}
	}

	if promptName {
		name, err = opt.prompt.profileName(name, "", names)
		if err != nil {
			return "", nil, err
		}
	}
	if err := unitsetup.ValidateProfileName(name); err != nil {
		return "", nil, err
	}
	if slices.Contains(names, name) {
		return "", nil, fmt.Errorf(i18n.T("profile.exists.rename"), name)
	}
	if !remote {
		o.source = source
		data, err := os.ReadFile(source)
		return name, data, err
	}
	o.source = source
	if opt.interactive() {
		clear := showProgress(i18n.T("remote.downloading"))
		defer clear()
	}
	data, err := downloadProfile(ctx, &downloadClient, source)
	if err != nil {
		return "", nil, err
	}
	return name, data, nil
}

func readDownloadLink(opt options) (string, error) {
	if opt.interactive() {
		return opt.prompt.linkPrompt().RunPrompt()
	}
	if term.IsTerminal(int(os.Stdin.Fd())) {
		return "", errors.New(i18n.T("remote.stdin.required"))
	}
	line := bufio.NewScanner(os.Stdin)
	if !line.Scan() {
		return "", errors.New(i18n.T("remote.stdin.failed"))
	}
	return line.Text(), nil
}

const maxProfileBytes = 32 << 20

var downloadClient = http.Client{
	Timeout: 30 * time.Second,
	CheckRedirect: func(req *http.Request, via []*http.Request) error {
		if len(via) >= 10 {
			return errors.New(i18n.T("remote.redirect.limit"))
		}
		last := via[len(via)-1].URL
		if last.Scheme == "https" && req.URL.Scheme != "https" {
			return errors.New(i18n.T("remote.redirect.scheme"))
		}
		// The source path/query may contain a subscription token.
		req.Header.Del("Referer")
		if req.URL.Host != last.Host || req.URL.Scheme != last.Scheme {
			req.Header.Del("Authorization")
		}
		return nil
	},
}

func downloadProfile(ctx context.Context, client *http.Client, raw string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, raw, nil)
	if err != nil || (req.URL.Scheme != "https" && req.URL.Scheme != "http") || req.URL.Hostname() == "" {
		return nil, errors.New(i18n.T("remote.url.invalid"))
	}
	req.Header.Set("Accept", "application/json, text/plain;q=0.9, */*;q=0.5")
	req.Header.Set("User-Agent", "sbm/"+version)
	resp, err := client.Do(req)
	if err != nil {
		// net/http errors include the full URL. Keep source credentials out of diagnostics.
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		var timeout net.Error
		if errors.As(err, &timeout) && timeout.Timeout() {
			return nil, errors.New(i18n.T("remote.timeout"))
		}
		return nil, errors.New(i18n.T("remote.download.failed"))
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf(i18n.T("remote.http.status"), resp.StatusCode)
	}
	if resp.ContentLength > maxProfileBytes {
		return nil, errors.New(i18n.T("remote.size.limit"))
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxProfileBytes+1))
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, errors.New(i18n.T("remote.read.failed"))
	}
	if len(data) > maxProfileBytes {
		return nil, errors.New(i18n.T("remote.size.limit"))
	}
	// Let the bound core parse its own JSON extensions. Reject common subscription
	// landing pages, YAML and encoded node lists before requesting privileges.
	start := bytes.TrimSpace(data)
	if len(start) == 0 || !(start[0] == '{' || bytes.HasPrefix(start, []byte("//")) || bytes.HasPrefix(start, []byte("/*"))) {
		return nil, errors.New(i18n.T("remote.content.invalid"))
	}
	return data, nil
}

func promptProfileSource(opt options, previous string) (string, error) {
	const local, remote = "source.file", "source.remote"
	wasRemote := strings.HasPrefix(previous, "https://") || strings.HasPrefix(previous, "http://")
	choices := []string{local, remote}
	if wasRemote {
		choices = []string{remote, local}
	}
	label := i18n.T("source.choose")
	choice, err := opt.prompt.choicePrompt(label, choices, i18n.T).RunPrompt()
	if err != nil {
		return "", err
	}
	fmt.Fprintln(opt.prompt, opt.prompt.completed(label, i18n.T(choice)))
	if (choice == remote) != wasRemote {
		previous = ""
	}
	field := i18n.T("source.file.path")
	if choice == remote {
		field = i18n.T("profile.download.url")
	}
	p := opt.prompt.textPrompt(field, previous)
	p.Validate = func(value string) error {
		_, err := profileSourceValue(value, previous, choice == remote)
		return err
	}
	value, err := p.RunPrompt()
	if err != nil {
		return "", err
	}
	return profileSourceValue(value, previous, choice == remote)
}

// Retaining the recorded source only edits metadata. Check a replacement using
// the same path or URL that will be written into that metadata.
func profileSourceValue(value, previous string, remote bool) (string, error) {
	if previous != "" && value == previous {
		return previous, nil
	}
	value = strings.TrimSpace(value)
	if remote {
		return value, validateLink(value)
	}
	return localProfileSource(value)
}

func validateLink(value string) error {
	u, err := url.Parse(strings.TrimSpace(value))
	if err != nil || u.Hostname() == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return errors.New(i18n.T("remote.url.invalid"))
	}
	return nil
}

func localProfileSource(path string) (string, error) {
	if !filepath.IsAbs(path) {
		dir, err := os.Getwd()
		if err != nil {
			return "", err
		}
		// Join and Abs clean ".." before the filesystem can follow a symlink.
		path = dir + string(os.PathSeparator) + path
	}
	info, err := os.Stat(path)
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() {
		return "", errors.New(i18n.T("source.file.required"))
	}
	return path, nil
}
