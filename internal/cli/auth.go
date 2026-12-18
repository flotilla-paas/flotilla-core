package cli

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
)

const defaultAPIURL = "http://127.0.0.1:8099/api/v1"

func (a *App) runAuth(args []string) error {
	if len(args) == 0 {
		return usagef("auth subcommand is required")
	}
	sub := args[0]
	switch sub {
	case "login":
		return a.runAuthLogin(args[1:])
	case "logout":
		return a.runAuthLogout(args[1:])
	case "whoami", "status":
		return a.runWhoami(args[1:])
	default:
		return usagef("unknown auth subcommand %q", sub)
	}
}

func stdinIsTerminal(r io.Reader) bool {
	f, ok := r.(*os.File)
	if !ok {
		return false
	}
	info, err := f.Stat()
	if err != nil {
		return false
	}
	return info.Mode()&os.ModeCharDevice != 0
}

func splitInputLines(raw string) []string {
	raw = strings.ReplaceAll(raw, "\r\n", "\n")
	raw = strings.TrimSuffix(raw, "\n")
	if raw == "" {
		return nil
	}
	return strings.Split(raw, "\n")
}

func (a *App) readLoginCredentials(apiURLSet bool, defaultURL string) (string, string, error) {
	if stdinIsTerminal(a.stdin) {
		reader := bufio.NewReader(a.stdin)
		chosenURL := defaultURL
		if !apiURLSet {
			if _, err := fmt.Fprintf(a.stderr, "API URL [%s]: ", defaultURL); err != nil {
				return "", "", err
			}
			line, err := reader.ReadString('\n')
			if err != nil && !errors.Is(err, io.EOF) {
				return "", "", fmt.Errorf("read API URL: %w", err)
			}
			line = strings.TrimSpace(line)
			if line != "" {
				chosenURL = line
			}
		}
		if _, err := fmt.Fprint(a.stderr, "Admin password: "); err != nil {
			return "", "", err
		}
		password, err := reader.ReadString('\n')
		if err != nil && !errors.Is(err, io.EOF) {
			return "", "", fmt.Errorf("read password: %w", err)
		}
		password = strings.TrimRight(password, "\r\n")
		if password == "" {
			return "", "", usagef("admin password is required")
		}
		return chosenURL, password, nil
	}
	raw, err := io.ReadAll(a.stdin)
	if err != nil {
		return "", "", fmt.Errorf("read input: %w", err)
	}
	lines := splitInputLines(string(raw))
	chosenURL := defaultURL
	password := ""
	if apiURLSet {
		if len(lines) == 0 {
			return "", "", usagef("admin password is required")
		}
		password = lines[0]
	} else {
		if _, err := fmt.Fprintf(a.stderr, "API URL [%s]: ", defaultURL); err != nil {
			return "", "", err
		}
		if len(lines) >= 2 {
			if strings.TrimSpace(lines[0]) != "" {
				chosenURL = strings.TrimSpace(lines[0])
			}
			password = lines[1]
		} else if len(lines) == 1 {
			password = lines[0]
		}
	}
	if _, err := fmt.Fprint(a.stderr, "Admin password: "); err != nil {
		return "", "", err
	}
	if password == "" {
		return "", "", usagef("admin password is required")
	}
	return chosenURL, password, nil
}

func tokenPrefix(token string) string {
	if len(token) > 12 {
		return token[:12]
	}
	return token
}

func (a *App) runAuthLogin(args []string) error {
	res, err := parseCommandArgs(args, map[string]flagDef{
		"name":       {Canonical: "name", TakesValue: true},
		"token-name": {Canonical: "name", TakesValue: true},
		"username":   {Canonical: "username", TakesValue: true},
	})
	if err != nil {
		return err
	}
	if res.help {
		return a.printHelp("usage: flotilla auth login [--name TOKEN_NAME] [--api-url URL] [--ca-file PATH]")
	}
	if err := extraArgs(res, 0); err != nil {
		return err
	}
	tokenName := strings.TrimSpace(res.get("name"))
	if tokenName == "" {
		tokenName = "flotilla-cli"
	}
	username := strings.TrimSpace(res.get("username"))
	if username == "" {
		username = "admin"
	}
	defaultURL := a.settings.APIURL
	if strings.TrimSpace(defaultURL) == "" {
		defaultURL = defaultAPIURL
	}
	chosenURL, password, err := a.readLoginCredentials(a.global.APIURLSet, defaultURL)
	if err != nil {
		return err
	}
	ctx := context.Background()
	client, err := newClient(chosenURL, "", a.settings.CAFile, true)
	if err != nil {
		return err
	}
	origin := client.origin()
	loginOpts := requestOptions{
		IdempotencyKey: a.global.IdempotencyKey,
		NoAuth:         true,
		Headers:        map[string]string{"Origin": origin},
	}
	loginData, err := client.DoJSON(ctx, http.MethodPost, "/auth/login", nil, map[string]string{
		"username": username,
		"password": password,
	}, loginOpts)
	if err != nil {
		return err
	}
	var loginResp LoginResponse
	if err := json.Unmarshal(loginData, &loginResp); err != nil {
		return fmt.Errorf("decode login response: %w", err)
	}
	tokenHeaders := map[string]string{"Origin": origin}
	if loginResp.CSRFToken != "" {
		tokenHeaders["X-CSRF-Token"] = loginResp.CSRFToken
	}
	tokenOpts := requestOptions{
		IdempotencyKey: a.global.IdempotencyKey,
		NoAuth:         true,
		Headers:        tokenHeaders,
	}
	tokenData, err := client.DoJSON(ctx, http.MethodPost, "/auth/tokens", nil, map[string]string{
		"name": tokenName,
	}, tokenOpts)
	if err != nil {
		return err
	}
	var tokenResp TokenCreateResponse
	if err := json.Unmarshal(tokenData, &tokenResp); err != nil {
		return fmt.Errorf("decode token response: %w", err)
	}
	if tokenResp.Token == "" {
		return errors.New("token response did not include a token")
	}
	next := a.stored
	next.APIURL = client.APIURL()
	next.Token = tokenResp.Token
	next.TokenID = tokenResp.APIToken.ID
	next.TokenName = tokenName
	next.CAFile = a.settings.CAFile
	if err := SaveConfig(a.cfgPath, next); err != nil {
		return err
	}
	_, logoutErr := client.DoJSON(ctx, http.MethodPost, "/auth/logout", nil, map[string]any{}, tokenOpts)
	ignoreError(logoutErr)
	a.settings = next
	if a.global.JSON {
		data, err := json.Marshal(map[string]any{
			"authenticated": true,
			"api_url":       next.APIURL,
			"username":      username,
			"token_name":    tokenName,
			"token_id":      string(tokenResp.APIToken.ID),
		})
		if err != nil {
			return err
		}
		return a.writeJSON(data)
	}
	_, err = fmt.Fprintf(a.stdout, "logged in to %s as %s\n", next.APIURL, username)
	return err
}

func (a *App) runAuthLogout(args []string) error {
	res, err := parseCommandArgs(args, map[string]flagDef{})
	if err != nil {
		return err
	}
	if res.help {
		return a.printHelp("usage: flotilla auth logout")
	}
	if err := extraArgs(res, 0); err != nil {
		return err
	}
	var revokeErr error
	token := strings.TrimSpace(a.settings.Token)
	if token != "" && strings.TrimSpace(a.settings.APIURL) != "" {
		client, err := NewClient(a.settings.APIURL, token, a.settings.CAFile)
		if err != nil {
			revokeErr = err
		} else {
			ctx := context.Background()
			tokenID := a.settings.TokenID
			if tokenID == "" {
				data, listErr := client.DoJSON(ctx, http.MethodGet, "/auth/tokens", nil, nil, a.requestOptions())
				if listErr == nil {
					var list TokenListResponse
					if json.Unmarshal(data, &list) == nil {
						prefix := tokenPrefix(token)
						for _, item := range list.Tokens {
							if item.Prefix == prefix {
								tokenID = item.ID
								break
							}
						}
					}
				}
			}
			if tokenID != "" {
				path := "/auth/tokens/" + url.PathEscape(string(tokenID))
				if _, err := client.DoJSON(ctx, http.MethodDelete, path, nil, nil, a.requestOptions()); err != nil {
					var apiErr *APIError
					if !errors.As(err, &apiErr) || apiErr.HTTPStatus != http.StatusNotFound {
						revokeErr = err
					}
				}
			}
		}
	}
	if err := RemoveConfig(a.cfgPath); err != nil && revokeErr == nil {
		revokeErr = err
	}
	a.settings.Token = ""
	a.settings.TokenID = ""
	if revokeErr != nil {
		return revokeErr
	}
	if a.global.JSON {
		return a.writeJSON([]byte(`{"status":"logged_out"}`))
	}
	_, err = fmt.Fprintln(a.stdout, "logged out")
	return err
}

func (a *App) runWhoami(args []string) error {
	res, err := parseCommandArgs(args, map[string]flagDef{})
	if err != nil {
		return err
	}
	if res.help {
		return a.printHelp("usage: flotilla whoami")
	}
	if err := extraArgs(res, 0); err != nil {
		return err
	}
	client, err := a.client(true)
	if err != nil {
		return err
	}
	data, err := client.DoJSON(context.Background(), http.MethodGet, "/auth/session", nil, nil, a.requestOptions())
	if err != nil {
		return err
	}
	var info SessionInfo
	if err := json.Unmarshal(data, &info); err != nil {
		return fmt.Errorf("decode session response: %w", err)
	}
	if a.global.JSON {
		return a.writeJSON(data)
	}
	tokenName := a.settings.TokenName
	if tokenName == "" {
		tokenName = "-"
	}
	return writeTable(a.stdout, []string{"CONTEXT", "VALUE"}, [][]string{
		{"api_url", client.APIURL()},
		{"admin", info.Admin.Username},
		{"admin_id", string(info.Admin.ID)},
		{"authenticated", fmt.Sprintf("%t", info.Authenticated)},
		{"token_name", tokenName},
	})
}

func (a *App) runVersion(args []string) error {
	res, err := parseCommandArgs(args, map[string]flagDef{})
	if err != nil {
		return err
	}
	if res.help {
		return a.printHelp("usage: flotilla version")
	}
	if err := extraArgs(res, 0); err != nil {
		return err
	}
	client, err := a.client(false)
	if err != nil {
		return err
	}
	data, err := client.DoJSON(context.Background(), http.MethodGet, "/version", nil, nil, a.requestOptions())
	if err != nil {
		return err
	}
	if a.global.JSON {
		return a.writeJSON(data)
	}
	var out struct {
		Name string `json:"name"`
		API  string `json:"api"`
	}
	if err := json.Unmarshal(data, &out); err != nil {
		return fmt.Errorf("decode version response: %w", err)
	}
	_, err = fmt.Fprintf(a.stdout, "%s api %s\n", out.Name, out.API)
	return err
}
