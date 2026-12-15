package admin

import (
	"context"
	"errors"
	"testing"

	"github.com/prasenjit/go-virtual/internal/models"
)

// petsListOnly is petsSpec without GET /pets/{id}, at a new version.
const petsListOnly = `openapi: 3.0.0
info:
  title: Pets
  version: "2"
paths:
  /pets:
    get:
      operationId: listPets
      responses:
        "200":
          description: ok
`

func TestReimportOrphansAndReattach(t *testing.T) {
	ctx := context.Background()
	s := newService(t)
	spec, op := createPets(t, s)
	if _, err := s.CreateResponse(ctx, op.ID, models.ResponseConfigInput{Name: "found"}); err != nil {
		t.Fatal(err)
	}
	if got := CountAttached(s.View(), op.ID); got.Responses != 1 || !HasConfig(s.View(), op.ID) {
		t.Fatalf("attached = %+v", got)
	}

	_, err := s.PreviewReimport(spec.ID, ReimportInput{})
	wantInvalid(t, err, "content is required")
	_, err = s.PreviewReimport(spec.ID, ReimportInput{Content: petsListOnly, RemovedPolicy: "keep"})
	wantInvalid(t, err, "removedPolicy")
	_, err = s.PreviewReimport("nope", ReimportInput{Content: petsListOnly})
	wantNotFound(t, err)

	p, err := s.PreviewReimport(spec.ID, ReimportInput{Content: petsListOnly})
	if err != nil {
		t.Fatalf("PreviewReimport: %v", err)
	}
	if p.PlanHash == "" || p.Summary.Removed != 1 || p.Lost.Responses != 1 || p.Info.NewVersion != "2" {
		t.Fatalf("preview = %+v", p)
	}

	_, err = s.Reimport(ctx, spec.ID, p.Rev, ReimportInput{Content: petsListOnly, PlanHash: "stale"})
	var changed *PlanChangedError
	if !errors.As(err, &changed) || changed.Preview.PlanHash != p.PlanHash || changed.Error() == "" {
		t.Fatalf("want *PlanChangedError, got %v", err)
	}

	res, err := s.Reimport(ctx, spec.ID, p.Rev, ReimportInput{Content: petsListOnly, PlanHash: p.PlanHash})
	if err != nil {
		t.Fatalf("Reimport: %v", err)
	}
	if res.Spec.Version != "2" || res.Spec.PreviousContent != petsSpec || len(res.Spec.OrphanedOperations) != 1 {
		t.Fatalf("spec after re-import = %+v", res.Spec)
	}
	orphan := res.Spec.OrphanedOperations[0]
	if o, ok := SpecOrphan(res.Spec, orphan.ID); !ok || o.Path != "/pets/{id}" {
		t.Fatalf("SpecOrphan = %+v %v", o, ok)
	}
	if _, ok := SpecOrphan(res.Spec, "nope"); ok {
		t.Fatal("SpecOrphan found a missing orphan")
	}

	var list *models.Operation
	for _, o := range s.View().Operations(spec.ID) {
		list = o
	}
	_, err = s.ReattachOrphan(ctx, spec.ID, orphan.ID, "", 0)
	wantInvalid(t, err, "operationId is required")
	_, err = s.ReattachOrphan(ctx, spec.ID, orphan.ID, "nope", 0)
	wantInvalid(t, err, "is not an operation of this spec")
	_, err = s.ReattachOrphan(ctx, spec.ID, "nope", list.ID, 0)
	wantNotFound(t, err)
	_, err = s.ReattachOrphan(ctx, "nope", orphan.ID, list.ID, 0)
	wantNotFound(t, err)

	after, err := s.ReattachOrphan(ctx, spec.ID, orphan.ID, list.ID, 0)
	if err != nil {
		t.Fatalf("ReattachOrphan: %v", err)
	}
	if len(after.OrphanedOperations) != 0 || CountAttached(s.View(), list.ID).Responses != 1 {
		t.Fatalf("reattach did not move the response: %+v", after.OrphanedOperations)
	}
}

func TestReimportDeletePolicyAndDeleteOrphan(t *testing.T) {
	ctx := context.Background()
	s := newService(t)
	spec, op := createPets(t, s)
	if _, err := s.CreateResponse(ctx, op.ID, models.ResponseConfigInput{Name: "found"}); err != nil {
		t.Fatal(err)
	}

	// Removing with "delete" drops the configuration and keeps no orphan.
	res, err := s.Reimport(ctx, spec.ID, 0, ReimportInput{Content: petsListOnly, RemovedPolicy: RemovedDelete})
	if err != nil {
		t.Fatalf("Reimport delete: %v", err)
	}
	if len(res.Spec.OrphanedOperations) != 0 || CountAttached(s.View(), op.ID).Responses != 0 {
		t.Fatalf("delete policy kept configuration: %+v", res.Spec.OrphanedOperations)
	}

	// Back to the full spec, then orphan again and delete the orphan.
	if _, err := s.Reimport(ctx, spec.ID, 0, ReimportInput{Content: petsSpec}); err != nil {
		t.Fatalf("Reimport back: %v", err)
	}
	var byID *models.Operation
	for _, o := range s.View().Operations(spec.ID) {
		if o.Path == "/pets/{id}" {
			byID = o
		}
	}
	if _, err := s.CreateResponse(ctx, byID.ID, models.ResponseConfigInput{Name: "found"}); err != nil {
		t.Fatal(err)
	}
	res, err = s.Reimport(ctx, spec.ID, 0, ReimportInput{Content: petsListOnly})
	if err != nil || len(res.Spec.OrphanedOperations) != 1 {
		t.Fatalf("Reimport orphan: %+v %v", res, err)
	}
	orphan := res.Spec.OrphanedOperations[0]
	after, err := s.DeleteOrphan(ctx, spec.ID, orphan.ID, 0)
	if err != nil || len(after.OrphanedOperations) != 0 || HasConfig(s.View(), orphan.ID) {
		t.Fatalf("DeleteOrphan: %+v %v", after, err)
	}

	_, err = s.Reimport(ctx, "nope", 0, ReimportInput{Content: petsSpec})
	wantNotFound(t, err)
	_, err = s.Reimport(ctx, spec.ID, 0, ReimportInput{})
	wantInvalid(t, err, "content is required")
	if _, err := s.Reimport(ctx, spec.ID, 0, ReimportInput{Content: "not: [an openapi"}); err == nil {
		t.Fatal("unparsable content was accepted")
	}
}
