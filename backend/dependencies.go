package main

import (
	"errors"
	"net/http"
	"slices"

	"github.com/jackc/pgx/v5"
)

func (a *app) setDependencies(w http.ResponseWriter, r *http.Request) {
	var p struct{ Dependencies []string }
	if !decode(w, r, &p) {
		return
	}
	if len(p.Dependencies) > 20 {
		fail(w, 400, "Up to 20 prerequisites are supported")
		return
	}
	id, owner, ctx := sqlID(r), uid(r), r.Context()
	slices.Sort(p.Dependencies)
	p.Dependencies = slices.Compact(p.Dependencies)
	for _, dep := range p.Dependencies {
		if !uuidRE.MatchString(dep) || dep == id {
			fail(w, 400, "Invalid prerequisite")
			return
		}
	}
	tx, err := a.db.Begin(ctx)
	if err != nil {
		internal(w, err)
		return
	}
	defer tx.Rollback(ctx)
	if err = lockOwner(ctx, tx, owner); err != nil {
		internal(w, err)
		return
	}
	var exists string
	err = tx.QueryRow(ctx, `SELECT id FROM tasks WHERE owner=$1 AND id=$2`, owner, id).Scan(&exists)
	if errors.Is(err, pgx.ErrNoRows) {
		fail(w, 404, "Task not found")
		return
	}
	if err != nil {
		internal(w, err)
		return
	}
	if p.Dependencies == nil {
		p.Dependencies = []string{}
	}
	var authorized int
	var cycle bool
	err = tx.QueryRow(ctx, `WITH RECURSIVE reach(id) AS(
 SELECT id FROM tasks WHERE owner=$1 AND id=ANY($3::uuid[])
 UNION SELECT d.dependency FROM task_dependencies d JOIN reach r ON r.id=d.task WHERE d.owner=$1)
 SELECT (SELECT count(*) FROM tasks WHERE owner=$1 AND id=ANY($3::uuid[])),EXISTS(SELECT 1 FROM reach WHERE id=$2)`, owner, id, p.Dependencies).Scan(&authorized, &cycle)
	if err != nil {
		internal(w, err)
		return
	}
	if authorized != len(p.Dependencies) {
		fail(w, 404, "Prerequisite task not found")
		return
	}
	if cycle {
		fail(w, 409, "Adding this prerequisite would create a cycle")
		return
	}
	if _, err = tx.Exec(ctx, `DELETE FROM task_dependencies WHERE owner=$1 AND task=$2`, owner, id); err == nil {
		_, err = tx.Exec(ctx, `INSERT INTO task_dependencies(owner,task,dependency) SELECT $1,$2,dep FROM unnest($3::uuid[]) dep`, owner, id, p.Dependencies)
	}
	if err == nil {
		_, err = tx.Exec(ctx, `INSERT INTO audit(owner,event) VALUES($1,'Task prerequisites updated')`, owner)
	}
	if err == nil {
		err = tx.Commit(ctx)
	}
	if err != nil {
		internal(w, err)
		return
	}
	encode(w, 200, p.Dependencies)
}
