package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
)

// Project is a user-defined grouping of local plan series (方案 A: 侧栏分组).
//
// A project is purely local: it never reaches iCloud, and the occurrence/ICS
// contract is unaffected. Series.ProjectID == "" means 未分组 (stored as NULL).
// Duplicate project names are allowed on purpose — the ID is the identity.
type Project struct {
	ID         string
	Name       string
	Color      string
	SortOrder  int
	IsArchived bool
	CreatedAt  int64
	UpdatedAt  int64
}

// ProjectCount is one row of the project aggregate: a project row, or the
// synthetic 未分组 bucket (Ungrouped == true, Project.ID == "").
type ProjectCount struct {
	Project
	SeriesCount int
	Ungrouped   bool
}

const projectColumns = `id, name, color, sort_order, is_archived, created_at, updated_at`

func scanProject(row interface{ Scan(...any) error }) (Project, error) {
	var (
		p         Project
		color     sql.NullString
		archived  int
		createdAt sql.NullInt64
		updatedAt sql.NullInt64
		sortOrder int
		name      string
		id        string
	)
	if err := row.Scan(&id, &name, &color, &sortOrder, &archived, &createdAt, &updatedAt); err != nil {
		return Project{}, err
	}
	p = Project{
		ID:         id,
		Name:       name,
		Color:      strOrEmpty(color),
		SortOrder:  sortOrder,
		IsArchived: archived != 0,
	}
	if createdAt.Valid {
		p.CreatedAt = createdAt.Int64
	}
	if updatedAt.Valid {
		p.UpdatedAt = updatedAt.Int64
	}
	return p, nil
}

// validateProject normalises and checks one project row. The store rejects an
// empty name so a direct caller (tests, future importers) cannot create a
// nameless sidebar entry; the UI validation lives in app.go and gives the same
// message.
func validateProject(p Project) (Project, error) {
	p.Name = strings.TrimSpace(p.Name)
	p.Color = strings.TrimSpace(p.Color)
	if p.Name == "" {
		return Project{}, fmt.Errorf("store: project name must not be empty")
	}
	if len([]rune(p.Name)) > 60 {
		return Project{}, fmt.Errorf("store: project name %q is too long", p.Name)
	}
	return p, nil
}

// GetProjectQ loads one project from any querier.
func GetProjectQ(q Querier, id string) (Project, error) {
	p, err := scanProject(q.QueryRow(`SELECT `+projectColumns+` FROM projects WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return Project{}, fmt.Errorf("store: project %q: %w", id, ErrNotFound)
	}
	if err != nil {
		return Project{}, fmt.Errorf("store: get project %q: %w", id, err)
	}
	return p, nil
}

// GetProject loads one project by id.
func (s *Store) GetProject(ctx context.Context, id string) (Project, error) {
	return GetProjectQ(s.db, id)
}

// RequireProjectQ fails with ErrNotFound when the project does not exist. It is
// the explicit check behind "非空 projectId 必须存在"; the foreign key stays as
// the backstop so a bug can never leave a dangling reference behind.
func RequireProjectQ(q Querier, id string) error {
	if strings.TrimSpace(id) == "" {
		return nil
	}
	_, err := GetProjectQ(q, id)
	return err
}

// ListProjectsQ returns every project (archived included), sidebar order first.
func ListProjectsQ(q Querier) ([]Project, error) {
	rows, err := q.Query(`SELECT ` + projectColumns + ` FROM projects
		ORDER BY sort_order, name, id`)
	if err != nil {
		return nil, fmt.Errorf("store: list projects: %w", err)
	}
	defer rows.Close()
	out := []Project{}
	for rows.Next() {
		p, err := scanProject(rows)
		if err != nil {
			return nil, fmt.Errorf("store: scan project: %w", err)
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// ListProjects returns every project (archived included).
func (s *Store) ListProjects(ctx context.Context) ([]Project, error) {
	return ListProjectsQ(s.db)
}

// CreateProject inserts a project.
func (s *Store) CreateProject(ctx context.Context, in Project) (Project, error) {
	var out Project
	err := s.WithTx(ctx, func(tx *sql.Tx) error {
		var err error
		out, err = InsertProjectTx(tx, in)
		return err
	})
	return out, err
}

// InsertProjectTx inserts one project inside a transaction. A duplicate id is
// rejected by the primary key, a duplicate name is allowed (documented
// contract: identity is the id).
func InsertProjectTx(tx *sql.Tx, in Project) (Project, error) {
	in, err := validateProject(in)
	if err != nil {
		return Project{}, err
	}
	now := time.Now().UnixMilli()
	if in.CreatedAt == 0 {
		in.CreatedAt = now
	}
	in.UpdatedAt = now
	_, err = tx.Exec(`INSERT INTO projects (`+projectColumns+`)
		VALUES (?,?,?,?,?,?,?)`,
		in.ID, in.Name, nullStr(in.Color), in.SortOrder, boolInt(in.IsArchived),
		in.CreatedAt, in.UpdatedAt)
	if err != nil {
		return Project{}, fmt.Errorf("store: insert project %q: %w", in.ID, err)
	}
	return in, nil
}

// UpdateProject rewrites name/color/sort order/archived (created_at preserved).
func (s *Store) UpdateProject(ctx context.Context, in Project) (Project, error) {
	var out Project
	err := s.WithTx(ctx, func(tx *sql.Tx) error {
		var err error
		out, err = UpdateProjectTx(tx, in)
		return err
	})
	return out, err
}

// UpdateProjectTx rewrites one project (keeping created_at).
func UpdateProjectTx(tx *sql.Tx, in Project) (Project, error) {
	in, err := validateProject(in)
	if err != nil {
		return Project{}, err
	}
	in.UpdatedAt = time.Now().UnixMilli()
	res, err := tx.Exec(`UPDATE projects SET
			name = ?, color = ?, sort_order = ?, is_archived = ?, updated_at = ?
		WHERE id = ?`,
		in.Name, nullStr(in.Color), in.SortOrder, boolInt(in.IsArchived), in.UpdatedAt, in.ID)
	if err != nil {
		return Project{}, fmt.Errorf("store: update project %q: %w", in.ID, err)
	}
	if n, err := res.RowsAffected(); err == nil && n == 0 {
		return Project{}, fmt.Errorf("store: update project %q: %w", in.ID, ErrNotFound)
	}
	return in, nil
}

// DeleteProject unbinds and removes one project.
func (s *Store) DeleteProject(ctx context.Context, id string) error {
	return s.WithTx(ctx, func(tx *sql.Tx) error {
		return DeleteProjectTx(tx, id)
	})
}

// DeleteProjectTx removes a project WITHOUT touching series rows themselves:
// the series (and their occurrences, UIDs and remote events) stay exactly as
// they are and simply become 未分组.
//
// The explicit UPDATE keeps the semantics independent of the FK pragma; the
// `ON DELETE SET NULL` foreign key is the backstop for a raw project delete.
func DeleteProjectTx(tx *sql.Tx, id string) error {
	if strings.TrimSpace(id) == "" {
		return fmt.Errorf("store: delete project: empty id")
	}
	if _, err := tx.Exec(`UPDATE series SET project_id = NULL WHERE project_id = ?`, id); err != nil {
		return fmt.Errorf("store: ungroup series of project %q: %w", id, err)
	}
	res, err := tx.Exec(`DELETE FROM projects WHERE id = ?`, id)
	if err != nil {
		return fmt.Errorf("store: delete project %q: %w", id, err)
	}
	if n, err := res.RowsAffected(); err == nil && n == 0 {
		return fmt.Errorf("store: delete project %q: %w", id, ErrNotFound)
	}
	return nil
}

// projectCountsSQL is the ONE aggregate statement behind ListProjects:
//
//   - every project row with its series count, archived projects and inactive
//     series included (the sidebar shows the real size of a project);
//   - exactly one synthetic row for the 未分组 bucket (id NULL, count of series
//     with project_id IS NULL), so the ungrouped count comes from the same scan
//     instead of an N+1 loop;
//   - `c.project_id IS p.id` is SQLite's NULL-safe equality, which is what makes
//     the NULL project_id bucket join to the synthetic row.
const projectCountsSQL = `WITH counts AS (
	SELECT project_id, count(*) AS n FROM series GROUP BY project_id
)
SELECT
	coalesce(p.id, '')         AS project_id,
	coalesce(p.name, '')       AS name,
	coalesce(p.color, '')      AS color,
	coalesce(p.sort_order, 0)  AS sort_order,
	coalesce(p.is_archived, 0) AS is_archived,
	coalesce(c.n, 0)           AS series_count,
	CASE WHEN p.id IS NULL THEN 1 ELSE 0 END AS ungrouped
FROM (
	SELECT id, name, color, sort_order, is_archived FROM projects
	UNION ALL
	SELECT NULL, NULL, NULL, NULL, NULL
) AS p
LEFT JOIN counts c ON c.project_id IS p.id
ORDER BY ungrouped, sort_order, name, project_id`

// ProjectCountsQ returns every project plus the 未分组 bucket in one query, so
// the number of statements never grows with the number of projects.
func ProjectCountsQ(q Querier) ([]ProjectCount, error) {
	rows, err := q.Query(projectCountsSQL)
	if err != nil {
		return nil, fmt.Errorf("store: count project series: %w", err)
	}
	defer rows.Close()
	out := []ProjectCount{}
	for rows.Next() {
		var (
			c        ProjectCount
			archived int
			ungroup  int
		)
		if err := rows.Scan(&c.ID, &c.Name, &c.Color, &c.SortOrder, &archived,
			&c.SeriesCount, &ungroup); err != nil {
			return nil, fmt.Errorf("store: scan project count: %w", err)
		}
		c.IsArchived = archived != 0
		c.Ungrouped = ungroup != 0
		out = append(out, c)
	}
	return out, rows.Err()
}

// ProjectCounts returns every project plus the 未分组 bucket (one query).
func (s *Store) ProjectCounts(ctx context.Context) ([]ProjectCount, error) {
	return ProjectCountsQ(s.db)
}

// CountProjectSeriesQ reports how many series belong to one project (archived
// and inactive rows included). It backs the single-project view returned by
// CreateProject/UpdateProject.
func CountProjectSeriesQ(q Querier, id string) (int, error) {
	var n int
	if err := q.QueryRow(`SELECT count(*) FROM series WHERE project_id = ?`, id).Scan(&n); err != nil {
		return 0, fmt.Errorf("store: count series of project %q: %w", id, err)
	}
	return n, nil
}

// CountProjectSeries is CountProjectSeriesQ on the store handle.
func (s *Store) CountProjectSeries(ctx context.Context, id string) (int, error) {
	return CountProjectSeriesQ(s.db, id)
}
