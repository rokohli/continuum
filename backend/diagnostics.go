package main

import "net/http"

func (a *app) diagnostics(w http.ResponseWriter, r *http.Request) {
	a.query(w, r, `SELECT jsonb_build_object(
 'models',(SELECT jsonb_build_object('requests',count(*),'tokens',coalesce(sum(tokens),0),'reservedCents',coalesce(sum(reserved_cents),0),
 'failures',count(*) FILTER(WHERE failed),'averageLatencyMs',coalesce(round(avg(latency_ms)),0))
 FROM ai_usage WHERE owner=$1 AND created_at>=date_trunc('day',now(),'UTC')),
 'jobs',coalesce((SELECT jsonb_agg(to_jsonb(j) ORDER BY j.created_at DESC) FROM
 (SELECT j.kind,j.attempts,j.active,j.lease_until,j.available_at,j.error,j.created_at,c.provider
 FROM jobs j LEFT JOIN connections c ON(j.owner,j.target)=(c.owner,c.id)
 WHERE j.owner=$1 AND (j.error<>'' OR j.active) ORDER BY j.created_at DESC LIMIT 30) j),'[]'))`, uid(r))
}
func (a *app) sourceDetail(w http.ResponseWriter, r *http.Request) {
	a.query(w, r, `SELECT to_jsonb(s)-'owner'-'connection'-'remote_id'-'search'-'suppressed'||
 jsonb_build_object('conversation_id',(SELECT e.conversation FROM import_evidence e WHERE (e.owner,e.source)=(s.owner,s.id)
 ORDER BY e.conversation LIMIT 1),'projects',coalesce((SELECT jsonb_agg(DISTINCT p.name ORDER BY p.name) FROM source_entities x JOIN entities p
 ON (p.owner,p.id)=(x.owner,x.entity) WHERE (x.owner,x.source)=(s.owner,s.id) AND ` + activeRelationship + ` AND p.kind IN('repository','project')),'[]'))
 FROM sources s
 WHERE s.owner=$1 AND s.id=$2 AND NOT s.suppressed`, uid(r), sqlID(r))
}
