# wal-quota — dernier diagnostic automatique

- Mesuré : 2026-12-04T05:20:53Z
- Run : https://github.com/ftechnologies18/403shield/actions/runs/47273035630
- Lecture : git fetch + docs/ops/wal-quota-latest.md (aucune API REST requise, N°297)

```text
═══ N°296 — wal-quota : diagnostic bucket mikcloud-wal ═══
═══ 1. Bucket (source de vérité) ═══
objets: 10368 · total: 7.65 Go (plafond gratuit: 10 Go)
basebackup: 9 objets · 96 Mo
WAL: 10359 objets · 7741 Mo
upload le plus ancien: 2026-11-27T00:00:25.540000+00:00 · plus récent: 2026-12-04T05:15:29.188000+00:00
--- policy lifecycle active ---
[{"action":"DELETE","is-enabled":true,"name":"expire-7d","object-name-filter":null,"target":"objects","time-amount":7,"time-unit":"DAYS"}]
═══ 2. Production WAL réelle (mesure 60 s) ═══
WAL brut mesuré: 15.99 Mo/min ≈ 22.5 Go/jour BRUT
--- réglages WAL actuels ---
archive_mode | on | 
archive_timeout | 60 | s
checkpoint_completion_target | 0.9 | 
checkpoint_timeout | 900 | s
max_wal_size | 4096 | MB
wal_compression | zstd | 
wal_segment_size | 16777216 | B
--- pg_stat_archiver ---
archivés=80390 échecs=0 dernier_ok=2026-12-04 05:20:45.901005+00 dernier_ko=—
═══ 3. Top tables réécrites (upd | hot | dead | table | taille) ═══
2381193 | 2375237 | 106 | devices | 512 kB
1175948 | 1175293 | 30 | routers | 1152 kB
1160652 | 1135489 | 644 | hotspot_users | 4168 kB
1152148 | 1151326 | 347 | line_quality | 1032 kB
1038899 | 983652 | 36 | sessions | 240 kB
912349 | 912349 | 19 | health_checkpoint | 64 kB
394881 | 433 | 1165 | commands | 7888 kB
158454 | 151440 | 4 | traffic | 344 kB
105550 | 105541 | 22 | settings | 704 kB
69864 | 69829 | 63 | volume_days | 256 kB
4137 | 4135 | 16 | vpn_peers | 96 kB
145 | 145 | 14 | admin_users | 80 kB
═══ 4. pg_stat_statements — top émetteurs WAL cumulés ═══
pg_stat_statements indisponible
═══ 5. Local / timers / disque ═══
WAL local en attente d'upload: 2866 fichiers
last_run=2026-12-04T05:20:24Z
new=5 skip=2865 fail=0 disk=31%
Fri 2026-12-04 05:25:00 UTC   4min 8s Fri 2026-12-04 05:20:05 UTC      46s ago mikcloud-wal-upload.timer      mikcloud-wal-upload.service
/dev/sda1        48G   15G   34G  31% /
289M	/var/lib/postgresql/18/main/pg_wal
═══ DIAGNOSTIC TERMINÉ — aucun changement appliqué ═══
```
