# wal-quota — dernier diagnostic automatique

- Mesuré : 2026-12-01T22:49:22Z
- Run : https://github.com/ftechnologies18/403shield/actions/runs/46763516978
- Lecture : git fetch + docs/ops/wal-quota-latest.md (aucune API REST requise, N°297)

```text
═══ N°296 — wal-quota : diagnostic bucket mikcloud-wal ═══
═══ 1. Bucket (source de vérité) ═══
objets: 11426 · total: 8.53 Go (plafond gratuit: 10 Go)
basebackup: 8 objets · 85 Mo
WAL: 11418 objets · 8653 Mo
upload le plus ancien: 2026-11-24T00:00:24.855000+00:00 · plus récent: 2026-12-01T22:45:28.865000+00:00
--- policy lifecycle active ---
[{"action":"DELETE","is-enabled":true,"name":"expire-7d","object-name-filter":null,"target":"objects","time-amount":7,"time-unit":"DAYS"}]
═══ 2. Production WAL réelle (mesure 60 s) ═══
WAL brut mesuré: 15.89 Mo/min ≈ 22.3 Go/jour BRUT
--- réglages WAL actuels ---
archive_mode | on | 
archive_timeout | 60 | s
checkpoint_completion_target | 0.9 | 
checkpoint_timeout | 900 | s
max_wal_size | 4096 | MB
wal_compression | zstd | 
wal_segment_size | 16777216 | B
--- pg_stat_archiver ---
archivés=77129 échecs=0 dernier_ok=2026-12-01 22:48:23.417297+00 dernier_ko=—
═══ 3. Top tables réécrites (upd | hot | dead | table | taille) ═══
2260345 | 2254524 | 164 | devices | 512 kB
1128400 | 1127765 | 32 | routers | 1168 kB
1107367 | 1106580 | 369 | line_quality | 1016 kB
1102644 | 1078503 | 1078 | hotspot_users | 4168 kB
986979 | 935446 | 2 | sessions | 248 kB
874308 | 874308 | 18 | health_checkpoint | 64 kB
378060 | 419 | 444 | commands | 7800 kB
152487 | 145747 | 39 | traffic | 296 kB
101013 | 101004 | 35 | settings | 704 kB
67889 | 67856 | 42 | volume_days | 248 kB
3967 | 3965 | 14 | vpn_peers | 96 kB
143 | 143 | 12 | admin_users | 80 kB
═══ 4. pg_stat_statements — top émetteurs WAL cumulés ═══
pg_stat_statements indisponible
═══ 5. Local / timers / disque ═══
WAL local en attente d'upload: 2869 fichiers
last_run=2026-12-01T22:45:29Z
new=5 skip=2865 fail=0 disk=31%
Tue 2026-12-01 22:50:00 UTC      39s Tue 2026-12-01 22:45:09 UTC  4min 11s ago mikcloud-wal-upload.timer      mikcloud-wal-upload.service
/dev/sda1        48G   15G   33G  31% /
289M	/var/lib/postgresql/18/main/pg_wal
═══ DIAGNOSTIC TERMINÉ — aucun changement appliqué ═══
```
