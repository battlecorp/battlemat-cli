// Package config is the CLI's stored settings: named profiles, each a
// server and a token, in one file only its user can read.
package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
)

// DefaultURL is the server a profile uses when it names none.
const DefaultURL = "https://api.battlemat.app"

// DefaultProfile is the profile used when none is chosen.
const DefaultProfile = "default"

// Profile is one server and one credential for it.
type Profile struct {
	URL   string `json:"url,omitempty"`
	Token string `json:"token,omitempty"`
	// UserID and UserName are who the token is, kept from the sign-in so
	// that commands which need the user's id do not ask the server again.
	UserID   string `json:"user_id,omitempty"`
	UserName string `json:"user_name,omitempty"`
	// Game and Mat are the profile's defaults for --game and --mat.
	Game string `json:"game,omitempty"`
	Mat  string `json:"mat,omitempty"`
}

// File is the config file.
type File struct {
	Current  string              `json:"current_profile,omitempty"`
	Profiles map[string]*Profile `json:"profiles,omitempty"`

	path string
}

// Path is where the config file is: $BATTLEMAT_CONFIG, or battlemat's
// folder in the user's config directory.
func Path(env func(string) string) (string, error) {
	if path := env("BATTLEMAT_CONFIG"); path != "" {
		return path, nil
	}
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", fmt.Errorf("cannot find a config directory: %w", err)
	}
	return filepath.Join(dir, "battlemat", "config.json"), nil
}

// Load reads the config file. One that is not there is an empty config.
func Load(env func(string) string) (*File, error) {
	path, err := Path(env)
	if err != nil {
		return nil, err
	}
	file := &File{path: path, Profiles: map[string]*Profile{}}
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return file, nil
	}
	if err != nil {
		return nil, fmt.Errorf("cannot read %s: %w", path, err)
	}
	if err := json.Unmarshal(data, file); err != nil {
		return nil, fmt.Errorf("%s is not valid: %w", path, err)
	}
	if file.Profiles == nil {
		file.Profiles = map[string]*Profile{}
	}
	return file, nil
}

// Location is the file's path.
func (f *File) Location() string { return f.path }

// Profile is the named profile, made if it is not there yet.
func (f *File) Profile(name string) *Profile {
	if profile, ok := f.Profiles[name]; ok && profile != nil {
		return profile
	}
	profile := &Profile{}
	f.Profiles[name] = profile
	return profile
}

// Lookup is the named profile, or nil.
func (f *File) Lookup(name string) *Profile { return f.Profiles[name] }

// Names are the profiles' names, in order.
func (f *File) Names() []string {
	names := make([]string, 0, len(f.Profiles))
	for name := range f.Profiles {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// Save writes the file so that only its user can read it. The new file
// replaces the old in one step, so a failure leaves the old one whole.
func (f *File) Save() error {
	for name, profile := range f.Profiles {
		if profile == nil || *profile == (Profile{}) {
			delete(f.Profiles, name)
		}
	}
	data, err := json.MarshalIndent(f, "", "  ")
	if err != nil {
		return err
	}
	dir := filepath.Dir(f.path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("cannot create %s: %w", dir, err)
	}
	tmp, err := os.CreateTemp(dir, ".config-*.json")
	if err != nil {
		return fmt.Errorf("cannot write in %s: %w", dir, err)
	}
	defer os.Remove(tmp.Name())
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return err
	}
	if _, err := tmp.Write(append(data, '\n')); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmp.Name(), f.path); err != nil {
		return fmt.Errorf("cannot write %s: %w", f.path, err)
	}
	return nil
}
