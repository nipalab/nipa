package main

import (
	"github.com/nipalab/nipa/internal/client/cli"
	"github.com/nipalab/nipa/internal/client/gitimport"
	"github.com/nipalab/nipa/internal/client/usecase"
)

type Registry struct {
	authUsecase       *usecase.Auth
	repoUsecase       *usecase.Repo
	pushUsecase       *usecase.Push
	updateUsecase     *usecase.Update
	mergeUsecase      *usecase.Merge
	revertUsecase     *usecase.Revert
	diffUsecase       *usecase.Diff
	permissionUsecase *usecase.Permission
	mrUsecase         *usecase.MergeRequest
	issueUsecase      *usecase.Issue
	lockUsecase       *usecase.FileLock
	tagUsecase        *usecase.Tag
	versionUsecase    *usecase.Version
	externalsUsecase  *usecase.Externals
	blameUsecase      *usecase.Blame
	gitImporter       *gitimport.Importer
}

func (r *Registry) Auth() *usecase.Auth {
	return r.authUsecase
}

func (r *Registry) Repo() *usecase.Repo {
	return r.repoUsecase
}

func (r *Registry) Push() *usecase.Push {
	return r.pushUsecase
}

func (r *Registry) Update() *usecase.Update {
	return r.updateUsecase
}

func (r *Registry) Merge() *usecase.Merge {
	return r.mergeUsecase
}

func (r *Registry) Revert() *usecase.Revert {
	return r.revertUsecase
}

func (r *Registry) Diff() *usecase.Diff {
	return r.diffUsecase
}

func (r *Registry) Permission() *usecase.Permission {
	return r.permissionUsecase
}

func (r *Registry) MR() *usecase.MergeRequest {
	return r.mrUsecase
}

func (r *Registry) Issue() *usecase.Issue {
	return r.issueUsecase
}

func (r *Registry) Lock() *usecase.FileLock {
	return r.lockUsecase
}

func (r *Registry) Tag() *usecase.Tag {
	return r.tagUsecase
}

func (r *Registry) Version() *usecase.Version {
	return r.versionUsecase
}

func (r *Registry) Externals() *usecase.Externals {
	return r.externalsUsecase
}

func (r *Registry) Blame() cli.BlameRunner {
	return r.blameUsecase
}

func (r *Registry) GitImport() cli.GitImporter {
	return r.gitImporter
}
