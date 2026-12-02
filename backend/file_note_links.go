package main

import (
	"net/http"
	"path"
	"strings"

	"github.com/jackc/pgx/v5"
)

type indexedNote struct {
	ID   string `json:"id"`
	Path string `json:"path"`
	note fileNote
}

func (a *app) sourceNote(w http.ResponseWriter, r *http.Request) {
	rows, err := a.db.Query(r.Context(), `WITH current AS (
 SELECT s.connection,s.metadata->>'FilePath' AS path,
 CASE WHEN jsonb_typeof(c.config->'selected')='array' THEN c.config->'selected' ELSE '[]'::jsonb END AS folders
 FROM sources s
 JOIN connections c ON (c.owner,c.id)=(s.owner,s.connection)
 WHERE s.owner=$1 AND s.id=$2 AND s.kind='local_file' AND NOT s.suppressed AND s.metadata->>'FileType'='markdown'
 AND c.provider='files' AND c.status IN('connected','paused')
 ), vault AS (
 SELECT current.*,coalesce((SELECT folder FROM jsonb_array_elements_text(folders) folder
 WHERE folder<>'.' AND strpos(path,folder||'/')=1 LIMIT 1),'') AS root FROM current
 ) SELECT vault.path,vault.folders,s.id,s.metadata->>'FilePath',
 CASE WHEN s.metadata->>'FilePath'=vault.path THEN coalesce(s.metadata->'FileNote','{}')
 WHEN s.metadata->'FileNote'->'links' ?| ARRAY[vault.path,regexp_replace(vault.path,'^.*/',''),substr(vault.path,length(vault.root)+2)]
 THEN jsonb_build_object('links',s.metadata->'FileNote'->'links') ELSE '{}'::jsonb END
 FROM vault JOIN sources s ON s.owner=$1 AND s.connection=vault.connection
 WHERE s.kind='local_file' AND NOT s.suppressed AND s.metadata->>'FileType'='markdown' AND s.metadata->>'FileSection'='1'
 ORDER BY s.metadata->>'FilePath',s.id LIMIT 2500`, uid(r), sqlID(r))
	if err != nil {
		internal(w, err)
		return
	}
	var currentPath string
	var folders []string
	notes, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (indexedNote, error) {
		var item indexedNote
		err := row.Scan(&currentPath, &folders, &item.ID, &item.Path, &item.note)
		return item, err
	})
	if err != nil {
		internal(w, err)
		return
	}
	byPath, byName := map[string]indexedNote{}, map[string][]indexedNote{}
	for _, item := range notes {
		byPath[item.Path] = item
		name := path.Base(item.Path)
		byName[name] = append(byName[name], item)
	}
	current, ok := byPath[currentPath]
	if !ok {
		fail(w, 404, "Indexed note not found")
		return
	}
	vaultRoot := func(file string) string {
		for _, folder := range folders {
			if folder != "." && strings.HasPrefix(file, folder+"/") {
				return folder
			}
		}
		return "."
	}
	resolve := func(from, target string) (indexedNote, bool) {
		root := vaultRoot(from)
		if strings.Contains(target, "/") {
			if item, found := byPath[path.Join(root, target)]; found {
				return item, true
			}
			item, found := byPath[target]
			return item, found && vaultRoot(item.Path) == root
		}
		if sameFolder, ok := byPath[path.Join(path.Dir(from), target)]; ok {
			return sameFolder, true
		}
		var match indexedNote
		for _, item := range byName[target] {
			if vaultRoot(item.Path) != root {
				continue
			}
			if match.ID != "" {
				return indexedNote{}, false
			}
			match = item
		}
		return match, match.ID != ""
	}
	links, backlinks := []indexedNote{}, []indexedNote{}
	seen := map[string]bool{current.ID: true}
	for _, target := range current.note.Links {
		if item, found := resolve(currentPath, target); found && !seen[item.ID] {
			links = append(links, item)
			seen[item.ID] = true
		}
	}
	for _, item := range notes {
		for _, target := range item.note.Links {
			if linked, found := resolve(item.Path, target); found && linked.ID == current.ID && item.ID != current.ID {
				backlinks = append(backlinks, item)
				break
			}
		}
		if len(backlinks) == 50 {
			break
		}
	}
	encode(w, 200, map[string]any{"properties": current.note.Properties, "links": links, "backlinks": backlinks, "attachments": current.note.Attachments})
}
