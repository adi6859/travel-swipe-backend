# trip-ingest Specification

## Purpose

Admin-only intake of trip listings from external sources (scrapers, feeds, seeds), with
per-source content rights enforced on every stored field and reconciliation of listings that
disappear.

## Requirements

### Requirement: Register sources with content rights

`PUT /admin/v1/sources/{key}` (admin token) SHALL create or update a source with its rights
basis, publish, description and image permissions, attribution, evidence reference, optional
rights expiry and missing-grace runs.

#### Scenario: Research-only source

- **WHEN** a source is saved with `rights_basis: research_only`
- **THEN** its trips can never be published and `auto_publish` cannot be true

### Requirement: Apply rights changes to existing trips

Saving a source SHALL apply rights immediately: image visibility follows `image_allowed`,
revoking `description_allowed` erases stored descriptive text, losing publish rights moves
published trips to draft, and widening rights makes the next import rewrite every listing.

#### Scenario: Description rights revoked

- **WHEN** an admin turns `description_allowed` off
- **THEN** stored descriptions, itinerary text and inclusions of that source's trips are erased

### Requirement: Import listing batches

`POST /admin/v1/sources/{key}/imports` (admin token) SHALL accept up to 200 listings, reject
invalid listings individually, apply the rest in one transaction, skip unchanged listings and
serialize imports per source.

#### Scenario: Mixed batch

- **WHEN** a batch has 10 valid listings and 2 invalid ones
- **THEN** the run reports 10 applied and 2 `rejections` with per-field errors

#### Scenario: Concurrent import for one source

- **WHEN** a second import for the same source starts while one is running
- **THEN** it waits for the first to finish and is then applied against the updated state

#### Scenario: Disabled source

- **WHEN** an import targets a source with `enabled: false`
- **THEN** the response is `409 conflict` and nothing is applied

### Requirement: Reconcile complete runs

A batch marked `complete: true` SHALL be treated as the source's full catalogue: listings
missing from `missing_grace_runs` consecutive complete runs expire, and expired listings that
return are restored.

#### Scenario: Partial run

- **WHEN** a batch is sent with `complete: false`
- **THEN** no listing is expired by that run

### Requirement: Report import runs

`GET /admin/v1/sources/{key}/runs` (admin token) SHALL list recent runs newest first with
counts of received, inserted, updated, unchanged, rejected and expired listings.

#### Scenario: Inspect last run

- **WHEN** an admin lists runs with `limit=1`
- **THEN** the newest run is returned with its status and counts
