package api

import (
	"encoding/json"
	"net/http"

	"nexuscore/core/internal/config"
)

// maxSettingsBodyBytes bounds a settings PUT. The file is a flat map of
// environment variables; anything approaching this is not one.
const maxSettingsBodyBytes = 64 << 10

// Settings is the stored configuration file, read and written over HTTP so a
// browser can configure Core without anyone editing environment variables.
//
// It is separate from GET /api/v1/config, which reports what the *running* Core
// resolved to. These two answer different questions and it matters which you
// are looking at: a setting saved here and overridden by the environment
// appears in one and not the other, which is exactly the confusion `overridden`
// below exists to remove.
type settingsResponse struct {
	// Settings is what the file holds. Never a secret: the secrets key is
	// refused on the way in, and stored credentials live in the secrets store,
	// which has its own route and never returns a value either.
	Settings map[string]string `json:"settings"`

	// Overridden names the settings the environment is currently winning for.
	// Without it, saving a value that an env var shadows looks like a bug in
	// the page.
	Overridden []string `json:"overridden,omitempty"`

	// Path is where the file is, so an operator can find it without guessing.
	Path string `json:"path"`

	// RestartRequired is always true and is stated rather than implied: Core
	// reads its configuration once, at startup. A page that saved a listen
	// address and left the old one bound would be lying by omission.
	RestartRequired bool `json:"restart_required"`
}

// handleGetSettings is GET /api/v1/settings.
func (s *Server) handleGetSettings(w http.ResponseWriter, _ *http.Request) {
	path := config.FilePath()
	settings, err := config.ReadFile(path)
	if err != nil {
		s.writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.writeJSON(w, http.StatusOK, settingsResponse{
		Settings:        settings,
		Overridden:      config.EnvOverrides(settings),
		Path:            path,
		RestartRequired: true,
	})
}

// handlePutSettings is PUT /api/v1/settings. The body replaces the file whole.
//
// Whole and not merged, because a merge has no way to express "remove this
// setting" — and a settings page that can add a value but not take it away is
// one you end up editing the file to fix.
func (s *Server) handlePutSettings(w http.ResponseWriter, r *http.Request) {
	var settings map[string]string
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxSettingsBodyBytes)).Decode(&settings); err != nil {
		s.writeError(w, http.StatusBadRequest, "body must be a JSON object of NEXUSCORE_* settings: "+err.Error())
		return
	}
	path := config.FilePath()
	if err := config.WriteFile(path, settings); err != nil {
		// A rejected setting is the caller's mistake, not Core's: the only
		// refusals are a non-NEXUSCORE_ key and the secrets key.
		s.writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	s.writeJSON(w, http.StatusOK, settingsResponse{
		Settings:        settings,
		Overridden:      config.EnvOverrides(settings),
		Path:            path,
		RestartRequired: true,
	})
}
