package admin

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/prasenjit/go-virtual/internal/catalog"
	"github.com/prasenjit/go-virtual/internal/models"
)

// CreateResponse stores a new response config on operation opID, with the
// defaults the admin API has always applied: tag "default", status 200,
// empty headers and conditions, kind "manual".
func (s *Service) CreateResponse(ctx context.Context, opID string, in models.ResponseConfigInput) (*models.ResponseConfig, error) {
	op, ok := s.cat.View().Operation(opID)
	if !ok {
		return nil, NotFound("Operation not found")
	}

	kind := in.Kind
	if kind == "" {
		kind = models.ResponseKindManual
	}
	cfg := &models.ResponseConfig{
		ID:                 NewID(),
		OperationID:        opID,
		Name:               in.Name,
		Description:        in.Description,
		Tag:                NormalizeTag(in.Tag),
		Priority:           in.Priority,
		Conditions:         in.Conditions,
		ConditionTree:      in.ConditionTree,
		StatusCode:         in.StatusCode,
		Headers:            in.Headers,
		Body:               in.Body,
		Delay:              in.Delay,
		Enabled:            in.Enabled,
		Kind:               kind,
		CollectionResponse: in.CollectionResponse,
	}
	if cfg.Tag == "" {
		cfg.Tag = models.DefaultTagName
	}
	if cfg.StatusCode == 0 {
		cfg.StatusCode = 200
	}
	if cfg.Headers == nil {
		cfg.Headers = make(map[string]string)
	}
	if cfg.Conditions == nil {
		cfg.Conditions = make([]models.Condition, 0)
	}

	if errs := s.ValidateResponseKind(op, cfg.StatusCode, kind, cfg.Body, cfg.CollectionResponse); len(errs) > 0 {
		return nil, InvalidFields(errs)
	}
	if kind == models.ResponseKindCollection {
		cfg.Body = ""
	}

	// The catalog checks that the operation and the tag exist.
	if err := s.cat.Update(ctx, func(tx *catalog.Tx) error { return tx.Insert(cfg) }); err != nil {
		return nil, err
	}
	return cfg, nil
}

// ChangeResponse loads response config id in a transaction, lets apply
// change it, and stores it, checked against rev.
func (s *Service) ChangeResponse(ctx context.Context, id string, rev int64, apply func(tx *catalog.Tx, cfg *models.ResponseConfig) error) (*models.ResponseConfig, error) {
	var stored *models.ResponseConfig
	err := s.cat.Update(ctx, func(tx *catalog.Tx) error {
		cfg, found := tx.Response(id)
		if !found {
			return NotFound("Response config not found")
		}
		if err := apply(tx, cfg); err != nil {
			return err
		}
		cfg.Rev = rev
		if err := tx.Put(cfg); err != nil {
			return err
		}
		stored = cfg
		return nil
	})
	if err != nil {
		return nil, err
	}
	return stored, nil
}

// UpdateResponse applies the fields u sets to response config id. A
// collection response is checked against its operation again.
func (s *Service) UpdateResponse(ctx context.Context, id string, rev int64, u models.ResponseConfigUpdate) (*models.ResponseConfig, error) {
	return s.updateResponse(ctx, id, rev, u, false)
}

// UpdateResponseClearingTree is UpdateResponse that also removes the
// condition tree, so the flat conditions apply again.
func (s *Service) UpdateResponseClearingTree(ctx context.Context, id string, rev int64, u models.ResponseConfigUpdate) (*models.ResponseConfig, error) {
	return s.updateResponse(ctx, id, rev, u, true)
}

func (s *Service) updateResponse(ctx context.Context, id string, rev int64, u models.ResponseConfigUpdate, clearTree bool) (*models.ResponseConfig, error) {
	return s.ChangeResponse(ctx, id, rev, func(tx *catalog.Tx, cfg *models.ResponseConfig) error {
		if clearTree {
			cfg.ConditionTree = nil
		}
		if u.Name != nil {
			cfg.Name = *u.Name
		}
		if u.Description != nil {
			cfg.Description = *u.Description
		}
		if u.Tag != nil {
			cfg.Tag = NormalizeTag(*u.Tag)
			if cfg.Tag == "" {
				cfg.Tag = models.DefaultTagName
			}
		}
		if u.Priority != nil {
			cfg.Priority = *u.Priority
		}
		if u.Conditions != nil {
			cfg.Conditions = *u.Conditions
		}
		if u.ConditionTree != nil {
			cfg.ConditionTree = u.ConditionTree
		}
		if u.StatusCode != nil {
			cfg.StatusCode = *u.StatusCode
		}
		if u.Headers != nil {
			cfg.Headers = *u.Headers
		}
		if u.Body != nil {
			cfg.Body = *u.Body
		}
		if u.Delay != nil {
			cfg.Delay = *u.Delay
		}
		if u.Enabled != nil {
			cfg.Enabled = *u.Enabled
		}
		if u.CollectionResponse != nil {
			if !cfg.IsCollectionResponse() {
				return Invalid(`collectionResponse can only be updated on a response created with kind "collection"`)
			}
			cfg.CollectionResponse = u.CollectionResponse
		}

		if cfg.IsCollectionResponse() {
			op, found := tx.Operation(cfg.OperationID)
			if !found {
				return NotFound("Operation not found")
			}
			if errs := s.ValidateResponseKind(op, cfg.StatusCode, models.ResponseKindCollection, cfg.Body, cfg.CollectionResponse); len(errs) > 0 {
				return InvalidFields(errs)
			}
			cfg.Body = ""
		}
		return nil
	})
}

// DeleteResponse deletes response config id with its pipeline steps.
func (s *Service) DeleteResponse(ctx context.Context, id string, rev int64) error {
	return s.cat.Update(ctx, func(tx *catalog.Tx) error {
		if _, found := tx.Response(id); !found {
			return NotFound("Response config not found")
		}
		if err := tx.CheckRev(models.KindResponse, id, rev); err != nil {
			return err
		}
		return tx.Delete(models.KindResponse, id)
	})
}

// CloneResponse deep-copies response config id as a new manual response
// named name, together with its script bindings and collection mappings, in
// one transaction. The clone has origin "manual", recorded false, and no
// signature conditions.
func (s *Service) CloneResponse(ctx context.Context, id, name string) (*models.ResponseConfig, error) {
	var clone *models.ResponseConfig
	err := s.cat.Update(ctx, func(tx *catalog.Tx) error {
		src, found := tx.Response(id)
		if !found {
			return NotFound("Response config not found")
		}
		if name == "" {
			return Invalid("name is required")
		}

		conditions := make([]models.Condition, 0, len(src.Conditions))
		for _, cond := range src.Conditions {
			if cond.Source == models.SourceSignature {
				continue
			}
			conditions = append(conditions, cond)
		}
		headers := make(map[string]string, len(src.Headers))
		for k, v := range src.Headers {
			headers[k] = v
		}

		clone = &models.ResponseConfig{
			ID:                 NewID(),
			OperationID:        src.OperationID,
			Name:               name,
			Description:        src.Description,
			Tag:                src.Tag,
			Priority:           src.Priority,
			Conditions:         conditions,
			ConditionTree:      cloneConditionTree(src.ConditionTree),
			StatusCode:         src.StatusCode,
			Headers:            headers,
			Body:               src.Body,
			Delay:              src.Delay,
			Enabled:            src.Enabled,
			Origin:             models.ResponseOriginManual,
			Recorded:           false,
			Kind:               src.Kind,
			CollectionResponse: cloneCollectionResponseConfig(src.CollectionResponse),
		}
		if err := tx.Insert(clone); err != nil {
			return err
		}

		// The transaction's reads are private copies, so they can be
		// re-pointed at the clone and stored under new IDs.
		scope := models.ResponseScope(id)
		for _, b := range tx.Bindings(scope) {
			b.ID, b.ResponseConfigID, b.Rev = NewID(), clone.ID, 0
			if err := tx.Insert(b); err != nil {
				return err
			}
		}
		for _, m := range tx.Mappings(scope) {
			m.ID, m.ResponseConfigID, m.Rev = NewID(), clone.ID, 0
			if err := tx.Insert(m); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return clone, nil
}

// ValidateResponseKind enforces the invariants between kind and
// cr/body for a create or update. op is the owning operation and
// statusCode the response's, both used to check the collection response
// against the spec's response schema. It returns one entry per problem.
func (s *Service) ValidateResponseKind(op *models.Operation, statusCode int, kind models.ResponseKind, body string, cr *models.CollectionResponseConfig) []string {
	if kind != models.ResponseKindCollection {
		if cr != nil {
			return []string{`collectionResponse is only allowed when kind is "collection"`}
		}
		return nil
	}

	var errs []string
	if strings.TrimSpace(body) != "" {
		errs = append(errs, "a collection response cannot have a manual body value")
	}
	if cr == nil {
		return append(errs, `collectionResponse is required when kind is "collection"`)
	}
	errs = append(errs, cr.Validate()...)
	if len(errs) > 0 {
		return errs
	}

	if s.collResp == nil {
		return []string{"collection responses require a collection backend to be configured"}
	}
	spec, ok := s.cat.View().Spec(op.SpecID)
	if !ok {
		return []string{"could not load the operation's spec"}
	}
	crossErrs, err := s.collResp.ValidateAgainstOperation(spec.Content, op, &models.ResponseConfig{StatusCode: statusCode, CollectionResponse: cr})
	if err != nil {
		return []string{"could not validate collection response against the operation's spec: " + err.Error()}
	}
	return crossErrs
}

// cloneCollectionResponseConfig deep-copies src through JSON: every field
// is plain data.
func cloneCollectionResponseConfig(src *models.CollectionResponseConfig) *models.CollectionResponseConfig {
	if src == nil {
		return nil
	}
	data, err := json.Marshal(src)
	if err != nil {
		return nil
	}
	var dst models.CollectionResponseConfig
	if err := json.Unmarshal(data, &dst); err != nil {
		return nil
	}
	return &dst
}

// cloneConditionTree deep-copies a condition tree, leaving out signature
// leaves.
func cloneConditionTree(node *models.ConditionNode) *models.ConditionNode {
	if node == nil {
		return nil
	}
	if node.Condition != nil {
		if node.Condition.Source == models.SourceSignature {
			return nil
		}
		c := *node.Condition
		return &models.ConditionNode{Condition: &c}
	}
	var children []*models.ConditionNode
	for _, child := range node.Children {
		if cloned := cloneConditionTree(child); cloned != nil {
			children = append(children, cloned)
		}
	}
	if len(children) == 0 {
		return nil
	}
	return &models.ConditionNode{Operator: node.Operator, Children: children}
}
