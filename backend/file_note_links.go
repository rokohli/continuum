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
 ), candidates AS (
 SELECT connection,path,folders,root,
 lower(path) AS lpath,
 lower(regexp_replace(path,'^.*/','')) AS lbase,
 lower(CASE WHEN root='' THEN path ELSE substr(path,length(root)+2) END) AS lrel
 FROM vault
 ) SELECT c.path,c.folders,s.id,s.metadata->>'FilePath',
 CASE WHEN s.metadata->>'FilePath'=c.path THEN coalesce(s.metadata->'FileNote','{}')
 WHEN EXISTS (
  SELECT 1 FROM jsonb_array_elements_text(
   CASE WHEN jsonb_typeof(s.metadata->'FileNote'->'links')='array' THEN s.metadata->'FileNote'->'links' ELSE '[]'::jsonb END
  ) AS lnk
  WHERE lower(lnk) IN (
   c.lpath, c.lbase, c.lrel,
   regexp_replace(c.lpath,'\.markdown$','.md'),
   regexp_replace(c.lbase,'\.markdown$','.md'),
   regexp_replace(c.lrel,'\.markdown$','.md')
  )
 )
 THEN jsonb_build_object('links',s.metadata->'FileNote'->'links') ELSE '{}'::jsonb END
 FROM candidates c JOIN sources s ON s.owner=$1 AND s.connection=c.connection
 WHERE s.kind='local_file' AND NOT s.suppressed AND s.metadata->>'FileType'='markdown' AND s.metadata->>'FileSection'='1'
 AND (
  (c.root<>'' AND strpos(s.metadata->>'FilePath',c.root||'/')=1)
  OR (c.root='' AND NOT EXISTS(SELECT 1 FROM jsonb_array_elements_text(c.folders) f WHERE f<>'.' AND strpos(s.metadata->>'FilePath',f||'/')=1))
 )
 ORDER BY (s.metadata->>'FilePath'=c.path) DESC, s.metadata->>'FilePath', s.id LIMIT 2500`, uid(r), sqlID(r))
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
	byLowerPath, byLowerName := map[string][]indexedNote{}, map[string][]indexedNote{}
	byStemPath, byStemName := map[string][]indexedNote{}, map[string][]indexedNote{}
	for _, item := range notes {
		byPath[item.Path] = item
		name := path.Base(item.Path)
		byName[name] = append(byName[name], item)

		lp := strings.ToLower(item.Path)
		ln := strings.ToLower(name)
		byLowerPath[lp] = append(byLowerPath[lp], item)
		byLowerName[ln] = append(byLowerName[ln], item)

		if strings.HasSuffix(lp, ".markdown") {
			stem := lp[:len(lp)-len(".markdown")] + ".md"
			byStemPath[stem] = append(byStemPath[stem], item)
			byStemName[path.Base(stem)] = append(byStemName[path.Base(stem)], item)
		}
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
	uniqueInRoot := func(root string, groups ...[]indexedNote) (indexedNote, bool, int) {
		var match indexedNote
		seen := map[string]bool{}
		count := 0
		for _, items := range groups {
			for _, item := range items {
				if vaultRoot(item.Path) != root || seen[item.ID] {
					continue
				}
				seen[item.ID] = true
				count++
				match = item
			}
		}
		if count != 1 {
			return indexedNote{}, false, count
		}
		return match, true, 1
	}
	resolve := func(from, target string) (indexedNote, bool) {
		root := vaultRoot(from)
		lowerTarget := strings.ToLower(target)
		allowMarkdownStem := strings.HasSuffix(lowerTarget, ".md")
		if strings.Contains(target, "/") {
			joined := path.Join(root, target)
			if item, found := byPath[joined]; found && vaultRoot(item.Path) == root {
				return item, true
			}
			if item, found := byPath[target]; found && vaultRoot(item.Path) == root {
				return item, true
			}
			lowerJoined := strings.ToLower(joined)
			groups := [][]indexedNote{byLowerPath[lowerJoined], byLowerPath[lowerTarget]}
			if allowMarkdownStem {
				groups = append(groups, byStemPath[lowerJoined], byStemPath[lowerTarget])
			}
			item, found, _ := uniqueInRoot(root, groups...)
			return item, found
		}
		sameDir := path.Join(path.Dir(from), target)
		if sameFolder, ok := byPath[sameDir]; ok && vaultRoot(sameFolder.Path) == root {
			return sameFolder, true
		}
		lowerSameDir := strings.ToLower(sameDir)
		sameDirGroups := [][]indexedNote{byLowerPath[lowerSameDir]}
		if allowMarkdownStem {
			sameDirGroups = append(sameDirGroups, byStemPath[lowerSameDir])
		}
		if sameFolder, found, count := uniqueInRoot(root, sameDirGroups...); found {
			return sameFolder, true
		} else if count > 1 {
			return indexedNote{}, false
		}
		if item, found, count := uniqueInRoot(root, byName[target]); found {
			return item, true
		} else if count > 1 {
			return indexedNote{}, false
		}
		nameGroups := [][]indexedNote{byLowerName[lowerTarget]}
		if allowMarkdownStem {
			nameGroups = append(nameGroups, byStemName[lowerTarget])
		}
		item, found, _ := uniqueInRoot(root, nameGroups...)
		return item, found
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
