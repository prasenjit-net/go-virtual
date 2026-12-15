package admin

import (
	"context"
	"fmt"
	"sort"
	"time"

	"github.com/prasenjit/go-virtual/internal/catalog"
	"github.com/prasenjit/go-virtual/internal/models"
)

// CreateSpec parses in.Content and stores it as a new spec. Its operations
// are derived from the content, so storing the spec is the whole write.
func (s *Service) CreateSpec(ctx context.Context, in models.SpecInput) (*models.Spec, error) {
	parsed, err := s.parser.Parse(in.Content, in.BasePath)
	if err != nil {
		return nil, Invalid("Invalid OpenAPI spec: " + err.Error())
	}
	spec := parsed.Spec
	if in.Name != "" {
		spec.Name = in.Name
	}
	if in.Description != "" {
		spec.Description = in.Description
	}
	spec.EnabledTags = []string{}

	if err := s.cat.Update(ctx, func(tx *catalog.Tx) error { return tx.Insert(spec) }); err != nil {
		return nil, err
	}
	return spec, nil
}

// ChangeSpec loads spec id in a transaction, lets apply change it, and
// stores it, checked against rev. An error from apply that this package or
// the catalog does not classify is an *InvalidError.
func (s *Service) ChangeSpec(ctx context.Context, id string, rev int64, apply func(spec *models.Spec) error) (*models.Spec, error) {
	var stored *models.Spec
	err := s.cat.Update(ctx, func(tx *catalog.Tx) error {
		spec, found := tx.Spec(id)
		if !found {
			return NotFound("Spec not found")
		}
		if err := apply(spec); err != nil {
			return asInvalid(err)
		}
		spec.UpdatedAt = time.Now()
		spec.Rev = rev
		if err := tx.Put(spec); err != nil {
			return err
		}
		stored = spec
		return nil
	})
	if err != nil {
		return nil, err
	}
	return stored, nil
}

// UpdateSpec applies the fields u sets to spec id. Content is not one of
// them: a content change goes through re-import.
func (s *Service) UpdateSpec(ctx context.Context, id string, rev int64, u models.SpecUpdate) (*models.Spec, error) {
	return s.ChangeSpec(ctx, id, rev, func(spec *models.Spec) error { return s.applySpecUpdate(spec, u) })
}

// SpecConfig is a SpecUpdate plus the settings the admin API keeps on
// separate endpoints, for callers that set several at once.
type SpecConfig struct {
	models.SpecUpdate
	// EnabledTags replaces the tags whose responses are served.
	EnabledTags *[]string
	// Proxy and AI replace one half of the mode policy each, keeping the
	// other. They apply after SpecUpdate.ModePolicy.
	Proxy *models.ConditionalModeConfig
	AI    *models.ConditionalModeConfig
}

// ConfigureSpec applies c to spec id in one transaction.
func (s *Service) ConfigureSpec(ctx context.Context, id string, rev int64, c SpecConfig) (*models.Spec, error) {
	return s.ChangeSpec(ctx, id, rev, func(spec *models.Spec) error {
		if err := s.applySpecUpdate(spec, c.SpecUpdate); err != nil {
			return err
		}
		if c.EnabledTags != nil {
			tags, err := s.ValidateTagList(*c.EnabledTags)
			if err != nil {
				return err
			}
			spec.EnabledTags = tags
		}
		if c.Proxy != nil || c.AI != nil {
			policy := spec.EffectiveModePolicy()
			if c.Proxy != nil {
				policy.Proxy = *c.Proxy
			}
			if c.AI != nil {
				policy.AI = *c.AI
			}
			return s.SetModePolicy(spec, policy)
		}
		return nil
	})
}

func (s *Service) applySpecUpdate(spec *models.Spec, u models.SpecUpdate) error {
	if u.Name != nil {
		spec.Name = *u.Name
	}
	if u.BasePath != nil {
		// Operation paths follow: they are derived from the spec.
		spec.BasePath = *u.BasePath
	}
	if u.Description != nil {
		spec.Description = *u.Description
	}
	if u.Enabled != nil {
		spec.Enabled = *u.Enabled
	}
	if u.Tracing != nil {
		spec.Tracing = *u.Tracing
	}
	if u.UseExampleFallback != nil {
		spec.UseExampleFallback = *u.UseExampleFallback
	}
	if u.SignatureHeaders != nil {
		spec.SignatureHeaders = append([]string{}, (*u.SignatureHeaders)...)
	}
	if u.BackendURI != nil {
		if err := s.SetBackendURI(spec, *u.BackendURI); err != nil {
			return err
		}
	}
	if u.Mode != nil {
		if err := s.ApplySpecMode(spec, *u.Mode); err != nil {
			return err
		}
	}
	if u.ProxyMode != nil {
		if err := s.SetProxyMode(spec, *u.ProxyMode); err != nil {
			return err
		}
	}
	if u.ModePolicy != nil {
		if err := s.SetModePolicy(spec, *u.ModePolicy); err != nil {
			return err
		}
	}
	return nil
}

// DeleteSpec deletes spec id with everything attached to it (the catalog
// cascades), then clears its traces.
func (s *Service) DeleteSpec(ctx context.Context, id string, rev int64) error {
	if err := s.cat.Update(ctx, func(tx *catalog.Tx) error {
		if _, found := tx.Spec(id); !found {
			return NotFound("Spec not found")
		}
		if err := tx.CheckRev(models.KindSpec, id, rev); err != nil {
			return err
		}
		return tx.Delete(models.KindSpec, id)
	}); err != nil {
		return err
	}
	if s.tracing != nil {
		s.tracing.ClearTracesBySpec(id)
	}
	return nil
}

// SetBackendURI sets spec's backend URI. Clearing it turns proxy off.
func (s *Service) SetBackendURI(spec *models.Spec, uri string) error {
	spec.BackendURI = uri
	if uri == "" {
		policy := spec.EffectiveModePolicy()
		policy.Proxy.Enabled = false
		return s.SetModePolicy(spec, policy)
	}
	return nil
}

// SetProxyMode is the legacy proxy switch: on selects proxy mode, off
// returns a proxy spec to standard mode.
func (s *Service) SetProxyMode(spec *models.Spec, enabled bool) error {
	target := spec.EffectiveMode()
	if enabled {
		target = models.SpecModeProxy
	} else if spec.EffectiveMode() == models.SpecModeProxy {
		target = models.SpecModeStandard
	}
	return s.ApplySpecMode(spec, target)
}

// ApplySpecMode sets spec's mode policy from a legacy single mode.
func (s *Service) ApplySpecMode(spec *models.Spec, mode string) error {
	mode = models.NormalizeSpecMode(mode)
	policy := spec.EffectiveModePolicy()
	switch mode {
	case models.SpecModeProxy:
		if spec.BackendURI == "" {
			return fmt.Errorf("backendUri must be set before enabling proxy mode")
		}
		policy.Configured = true
		policy.AI.Enabled = false
		policy.Proxy.Enabled = true
	case models.SpecModeAI:
		if !s.AIConfigured() {
			return s.aiModeConfigurationError()
		}
		policy.Configured = true
		policy.AI.Enabled = true
		policy.Proxy.Enabled = false
	default:
		policy.Configured = true
		policy.AI.Enabled = false
		policy.Proxy.Enabled = false
	}
	return s.SetModePolicy(spec, policy)
}

// SetModePolicy validates policy and stores it on spec.
func (s *Service) SetModePolicy(spec *models.Spec, policy models.ModePolicy) error {
	policy.Normalize()
	if err := s.ValidateModePolicy(spec, policy); err != nil {
		return err
	}
	policy.Configured = true
	spec.ModePolicy = policy
	spec.NormalizeMode()
	return nil
}

// ValidateModePolicy checks policy's conditions and that what it turns on
// is usable: AI needs a configured provider, proxy a backend URI.
func (s *Service) ValidateModePolicy(spec *models.Spec, policy models.ModePolicy) error {
	policy.Normalize()

	if err := ValidateConditions(policy.AI.Conditions); err != nil {
		return fmt.Errorf("invalid ai conditions: %w", err)
	}
	if hasSignatureCondition(policy.AI.Conditions) {
		return fmt.Errorf("invalid ai conditions: signature conditions are only supported on operation responses")
	}
	if err := ValidateConditions(policy.Proxy.Conditions); err != nil {
		return fmt.Errorf("invalid proxy conditions: %w", err)
	}
	if hasSignatureCondition(policy.Proxy.Conditions) {
		return fmt.Errorf("invalid proxy conditions: signature conditions are only supported on operation responses")
	}
	if policy.AI.Enabled && !s.AIConfigured() {
		return s.aiModeConfigurationError()
	}
	if policy.Proxy.Enabled && (spec == nil || spec.BackendURI == "") {
		return fmt.Errorf("backendUri must be set before enabling proxy mode")
	}
	return nil
}

// AIConfigured reports whether an AI provider is configured.
func (s *Service) AIConfigured() bool { return s.ai != nil && s.ai.IsConfigured() }

func (s *Service) aiModeConfigurationError() error {
	if s.ai == nil {
		return fmt.Errorf("the selected AI provider must be configured before enabling AI mode")
	}
	return fmt.Errorf("%s must be configured before enabling AI mode", s.ai.ProviderDisplayName())
}

func hasSignatureCondition(conditions []models.Condition) bool {
	for _, cond := range conditions {
		if cond.Source == models.SourceSignature {
			return true
		}
	}
	return false
}

// ValidateConditions checks each condition's source, operator and key.
func ValidateConditions(conditions []models.Condition) error {
	validSources := make(map[string]struct{}, len(models.ValidSources()))
	for _, source := range models.ValidSources() {
		validSources[source] = struct{}{}
	}
	validOperators := make(map[string]struct{}, len(models.ValidOperators()))
	for _, operator := range models.ValidOperators() {
		validOperators[operator] = struct{}{}
	}

	for i, cond := range conditions {
		if _, ok := validSources[cond.Source]; !ok {
			return fmt.Errorf("condition %d has invalid source %q", i, cond.Source)
		}
		if _, ok := validOperators[cond.Operator]; !ok {
			return fmt.Errorf("condition %d has invalid operator %q", i, cond.Operator)
		}
		if cond.Source != models.SourceSignature && cond.Key == "" {
			return fmt.Errorf("condition %d key is required", i)
		}
	}
	return nil
}

// ValidateTagList normalizes tags, drops the default tag and duplicates,
// checks each exists, and returns them sorted.
func (s *Service) ValidateTagList(tags []string) ([]string, error) {
	view := s.cat.View()
	seen := make(map[string]struct{})
	result := make([]string, 0, len(tags))
	for _, tag := range tags {
		normalized := NormalizeTag(tag)
		if normalized == "" || normalized == models.DefaultTagName {
			continue
		}
		if _, ok := seen[normalized]; ok {
			continue
		}
		if _, ok := view.Tag(normalized); !ok {
			return nil, fmt.Errorf("tag %q not found", normalized)
		}
		seen[normalized] = struct{}{}
		result = append(result, normalized)
	}

	sort.Strings(result)
	return result, nil
}
