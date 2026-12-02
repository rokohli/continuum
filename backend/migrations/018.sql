ALTER TABLE connections ADD COLUMN sync_warning text NOT NULL DEFAULT '';

UPDATE connections SET sync_warning=error,error=''
WHERE provider='files' AND last_sync IS NOT NULL
AND error ~ '^Skipped [0-9]+ unreadable, oversized, empty, or textless files\.$';
