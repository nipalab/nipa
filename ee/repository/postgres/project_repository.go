package postgres

import (
	"context"
	"database/sql"
	"regexp"
	"strings"
	"time"

	sqlcPostgres "github.com/nipalab/nipa/ee/repository/postgres/sqlc"
	"github.com/nipalab/nipa/internal/domain"
	"github.com/nipalab/nipa/internal/repository/dbtx"
	"github.com/nipalab/nipa/internal/snow"
)

var nonAlphaNum = regexp.MustCompile(`[^a-z0-9]+`)

type ProjectRepository struct {
	tx      *dbtx.Transactor
	queries *sqlcPostgres.Queries
}

func NewProjectRepository(db *sql.DB) *ProjectRepository {
	return &ProjectRepository{tx: dbtx.NewTransactor(db), queries: sqlcPostgres.New(dbtx.New(db))}
}

func (r *ProjectRepository) Create(ctx context.Context, project domain.Project) (*domain.Project, error) {
	slug := project.Slug
	if slug == "" {
		slug = slugify(project.Name)
	}
	row, err := r.queries.CreateProject(ctx, sqlcPostgres.CreateProjectParams{
		ID:          project.ID.Int64(),
		OrgID:       project.OrgID.Int64(),
		Slug:        slug,
		Name:        project.Name,
		Description: project.Description,
	})
	if err != nil {
		return nil, handleError(err)
	}
	return toDomainProject(row), nil
}

// CreateWithDefaultBranch inserts the project and its default branch in one
// transaction, so a failure never leaves a project without its default branch.
func (r *ProjectRepository) CreateWithDefaultBranch(ctx context.Context, project domain.Project, defaultBranch domain.Branch) (*domain.Project, error) {
	slug := project.Slug
	if slug == "" {
		slug = slugify(project.Name)
	}
	var row sqlcPostgres.Project
	err := r.tx.WithinTx(ctx, func(ctx context.Context) error {
		q := r.queries
		var err error
		row, err = q.CreateProject(ctx, sqlcPostgres.CreateProjectParams{
			ID:          project.ID.Int64(),
			OrgID:       project.OrgID.Int64(),
			Slug:        slug,
			Name:        project.Name,
			Description: project.Description,
		})
		if err != nil {
			return handleError(err)
		}

		var commitID sql.NullInt64
		if defaultBranch.CommitID != nil {
			commitID = sql.NullInt64{Int64: defaultBranch.CommitID.Int64(), Valid: true}
		}
		if err := q.BranchCreate(ctx, sqlcPostgres.BranchCreateParams{
			ID:          defaultBranch.ID.Int64(),
			ProjectID:   defaultBranch.ProjectID.Int64(),
			Name:        defaultBranch.Name,
			Key:         defaultBranch.Name,
			CommitID:    commitID,
			IsDefault:   defaultBranch.IsDefault,
			IsProtected: defaultBranch.IsProtected,
		}); err != nil {
			return handleError(err)
		}

		return nil
	})
	if err != nil {
		return nil, err
	}
	return toDomainProject(row), nil
}

func (r *ProjectRepository) Get(ctx context.Context, id snow.ID) (*domain.Project, error) {
	row, err := r.queries.GetProject(ctx, id.Int64())
	if err != nil {
		return nil, handleError(err)
	}
	return toDomainProject(row), nil
}

func (r *ProjectRepository) GetByOrgIDAndSlug(ctx context.Context, orgID snow.ID, slug string) (*domain.Project, error) {
	row, err := r.queries.GetProjectByOrgIDAndSlug(ctx, sqlcPostgres.GetProjectByOrgIDAndSlugParams{
		OrgID: orgID.Int64(),
		Slug:  slug,
	})
	if err != nil {
		return nil, handleError(err)
	}
	return toDomainProject(row), nil
}

func (r *ProjectRepository) ListByOrgID(ctx context.Context, orgID snow.ID) ([]domain.Project, error) {
	rows, err := r.queries.ListProjectsByOrgId(ctx, orgID.Int64())
	if err != nil {
		return nil, handleError(err)
	}
	projects := make([]domain.Project, 0, len(rows))
	for _, row := range rows {
		projects = append(projects, *toDomainProject(row))
	}
	return projects, nil
}

func (r *ProjectRepository) Update(ctx context.Context, project domain.Project) (*domain.Project, error) {
	row, err := r.queries.UpdateProject(ctx, sqlcPostgres.UpdateProjectParams{
		Name:        project.Name,
		Description: project.Description,
		ID:          project.ID.Int64(),
	})
	if err != nil {
		return nil, handleError(err)
	}
	return toDomainProject(row), nil
}

func (r *ProjectRepository) Delete(ctx context.Context, id snow.ID) error {
	return r.queries.DeleteProject(ctx, id.Int64())
}

// GetDeleted returns a soft-deleted project of the organization.
func (r *ProjectRepository) GetDeleted(ctx context.Context, orgID, id snow.ID) (*domain.Project, error) {
	row, err := r.queries.GetDeletedProjectByOrgIDAndID(ctx, sqlcPostgres.GetDeletedProjectByOrgIDAndIDParams{
		ID:    id.Int64(),
		OrgID: orgID.Int64(),
	})
	if err != nil {
		return nil, handleError(err)
	}
	return toDomainProject(row), nil
}

// ListDeletedByOrgID lists the organization's soft-deleted projects, most
// recently deleted first.
func (r *ProjectRepository) ListDeletedByOrgID(ctx context.Context, orgID snow.ID) ([]domain.Project, error) {
	rows, err := r.queries.ListDeletedProjectsByOrgId(ctx, orgID.Int64())
	if err != nil {
		return nil, handleError(err)
	}
	projects := make([]domain.Project, 0, len(rows))
	for _, row := range rows {
		projects = append(projects, *toDomainProject(row))
	}
	return projects, nil
}

// Restore undeletes a project. With deletedSince set, only a project deleted
// at or after it is restored; it reports false when nothing matched.
func (r *ProjectRepository) Restore(ctx context.Context, id snow.ID, deletedSince *time.Time) (bool, error) {
	var deletedSinceArg sql.NullTime
	if deletedSince != nil {
		since := *deletedSince
		deletedSinceArg = sql.NullTime{Time: since, Valid: true}
	}
	affected, err := r.queries.RestoreProject(ctx, sqlcPostgres.RestoreProjectParams{
		ID:           id.Int64(),
		DeletedSince: deletedSinceArg,
	})
	if err != nil {
		return false, handleError(err)
	}
	return affected > 0, nil
}

// SetSetting writes one allow-listed key of the project's settings JSONB,
// leaving every other key (including unknown ones) untouched.
func (r *ProjectRepository) SetSetting(ctx context.Context, projectID snow.ID, key, value string) error {
	if _, ok := domain.ProjectSettingKeys[key]; !ok {
		return domain.NewErrorUser("unknown project setting " + key)
	}
	affected, err := r.queries.SetProjectSetting(ctx, sqlcPostgres.SetProjectSettingParams{
		Key:   key,
		Value: value,
		ID:    projectID.Int64(),
	})
	if err != nil {
		return handleError(err)
	}
	if affected == 0 {
		return handleError(sql.ErrNoRows)
	}
	return nil
}

func toDomainProject(row sqlcPostgres.Project) *domain.Project {
	settings, _ := domain.ParseProjectSettings(row.Settings)
	return &domain.Project{
		Settings:    settings,
		ID:          snow.ID(row.ID),
		OrgID:       snow.ID(row.OrgID),
		Slug:        row.Slug,
		Name:        row.Name,
		Description: row.Description,
		CreatedAt:   row.CreatedAt,
		UpdatedAt:   row.UpdatedAt,
		Deleted:     row.Deleted,
		DeletedAt:   nullTimePtr(row.DeletedAt),
	}
}

func slugify(s string) string {
	s = strings.ToLower(s)
	s = nonAlphaNum.ReplaceAllString(s, "-")
	s = strings.Trim(s, "-")
	return s
}
