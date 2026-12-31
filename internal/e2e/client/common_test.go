//go:build e2e

package client

import (
	"errors"
	"fmt"
	"math/rand"
	"net/http"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	e2eutils "github.com/simulot/immich-go/internal/e2e/e2eUtils"
)

const (
	adminEmail = "admin@immich.app"
	// adminPassword is well known on purpose: the e2e instance is disposable and listens on
	// loopback only. The environment variable e2e_admin_password overrides it.
	adminPassword = "admin"
)

// ImmichURL is the address of the Immich server under test.
var ImmichURL = strings.TrimSuffix(getEnv("e2e_url", "http://localhost:2283"), "/")

// TestMain checks that the server is up and provisions the admin before running the tests.
// The credentials are created through the API and live only in memory.
func TestMain(m *testing.M) {
	if err := pingServer(); err != nil {
		fmt.Fprintf(os.Stderr, "e2e: no Immich server at %s: %v\n", ImmichURL, err)
		fmt.Fprintln(os.Stderr, "Start one with scripts/e2e/e2e-start.sh, or set e2e_url to its address.")
		os.Exit(1)
	}
	if err := setupAdmin(); err != nil {
		fmt.Fprintf(os.Stderr, "e2e: can't provision the admin user on %s: %v\n", ImmichURL, err)
		os.Exit(1)
	}
	os.Exit(m.Run())
}

// pingServer returns an error when the Immich API doesn't answer.
func pingServer() error {
	client := http.Client{Timeout: 10 * time.Second}
	resp, err := client.Get(ImmichURL + "/api/server/ping")
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("unexpected answer to the ping: %s", resp.Status)
	}
	return nil
}

// setupAdmin creates the admin user, or reuses the one of a previous run, and creates an API
// key for this run.
func setupAdmin() error {
	password := getEnv("e2e_admin_password", adminPassword)

	// The sign-up fails when the instance already has an admin. The login then tells whether
	// it is ours; if it isn't, both errors are reported.
	signUpErr := e2eutils.AdminSetup(adminEmail, password, "e2e admin")
	tk, err := e2eutils.UserLogin(adminEmail, password)
	if err != nil {
		return errors.Join(signUpErr, err)
	}
	err = e2eutils.SetUserOnboarding(tk, true)
	if err != nil {
		return err
	}
	key, err := createAPIKey(tk, "all")
	if err != nil {
		return err
	}
	addUser(user{Email: adminEmail, Password: password, APIKey: key})
	return nil
}

// getEnv returns environment variable value or default
func getEnv(key, defaultValue string) string {
	if value := os.Getenv(key); value != "" {
		return value
	}
	return defaultValue
}

type user struct {
	Email,
	Password, APIKey string
}

// users holds the credentials created during the run, indexed by email.
// Parallel tests create users concurrently: use addUser and getUser to access it.
var (
	users     = map[string]user{}
	usersLock sync.Mutex
)

func addUser(u user) {
	usersLock.Lock()
	defer usersLock.Unlock()
	users[u.Email] = u
}

func getUser(email string) (user, error) {
	usersLock.Lock()
	defer usersLock.Unlock()
	if u, ok := users[email]; ok {
		return u, nil
	}
	return user{}, errors.New("not found")
}

// createUser creates a fresh user through the API, with an API key that has the permissions
// named keyName.
func createUser(keyName string) (user, error) {
	adm, err := getUser(adminEmail)
	if err != nil {
		return user{}, err
	}
	admtk, err := e2eutils.UserLogin(adminEmail, adm.Password)
	if err != nil {
		return user{}, err
	}
	name := randomString(8)
	email := name + "@immich.app"
	password := name
	u := user{Password: password, Email: email}

	err = e2eutils.CreateUser(admtk, email, password, email)
	if err != nil {
		return u, err
	}
	tk, err := e2eutils.UserLogin(email, password)
	if err != nil {
		return u, err
	}
	err = e2eutils.SetUserOnboarding(tk, true)
	if err != nil {
		return u, err
	}
	key, err := createAPIKey(tk, keyName)
	if err != nil {
		return u, err
	}
	u.APIKey = key
	addUser(u)
	return u, nil
}

func createAPIKey(tk e2eutils.Token, keyName string) (string, error) {
	p := permissions[keyName]
	if p == nil {
		return "", fmt.Errorf("unknown key name: %s", keyName)
	}

	key, err := e2eutils.CreateApiKey(tk, keyName, p)
	if err != nil {
		return "", err
	}
	return key, nil
}

var permissions map[string][]string = map[string][]string{
	"minimal": {
		`asset.read`,
		`asset.statistics`,
		`asset.update`,
		`asset.upload`,
		`asset.copy`,
		`asset.delete`,
		`asset.download`,
		`album.create`,
		`album.read`,
		`albumAsset.create`,
		`job.create`,
		`job.read`,
		`server.about`,
		`stack.create`,
		`tag.asset`,
		`tag.create`,
		`tag.read`,
		`user.read`,
	},
	"all": {
		"all",
	},
}

const charset = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789"

func randomString(n int) string {
	sb := strings.Builder{}
	sb.Grow(n)
	for i := 0; i < n; i++ {
		sb.WriteByte(charset[rand.Intn(len(charset))])
	}
	return sb.String()
}
