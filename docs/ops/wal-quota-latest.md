# wal-quota — dernier diagnostic automatique

- Mesuré : 2026-12-03T03:58:44Z
- Run : https://github.com/ftechnologies18/403shield/actions/runs/47031600285
- Lecture : git fetch + docs/ops/wal-quota-latest.md (aucune API REST requise, N°297)

```text
═══ N°296 — wal-quota : diagnostic bucket mikcloud-wal ═══
═══ 1. Bucket (source de vérité) ═══
objets: 10301 · total: 7.65 Go (plafond gratuit: 10 Go)
basebackup: 9 objets · 96 Mo
WAL: 10292 objets · 7739 Mo
upload le plus ancien: 2026-11-26T00:00:24.678000+00:00 · plus récent: 2026-12-03T03:55:27.461000+00:00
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
archivés=78882 échecs=0 dernier_ok=2026-12-03 03:58:18.114426+00 dernier_ko=—
═══ 3. Top tables réécrites (upd | hot | dead | table | taille) ═══
2326169 | 2320247 | 111 | devices | 512 kB
1153834 | 1153190 | 14 | routers | 1152 kB
1133624 | 1108932 | 739 | hotspot_users | 4168 kB
1131844 | 1131023 | 361 | line_quality | 1024 kB
1014735 | 961366 | 29 | sessions | 248 kB
895932 | 895932 | 12 | health_checkpoint | 64 kB
387241 | 431 | 169 | commands | 7808 kB
155730 | 148842 | 11 | traffic | 336 kB
103443 | 103434 | 42 | settings | 704 kB
68990 | 68957 | 40 | volume_days | 248 kB
4067 | 4065 | 18 | vpn_peers | 96 kB
145 | 145 | 14 | admin_users | 80 kB
═══ 4. pg_stat_statements — top émetteurs WAL cumulés ═══
pg_stat_statements indisponible
═══ 5. Local / timers / disque ═══
WAL local en attente d'upload: 2871 fichiers
last_run=2026-12-03T03:55:27Z
new=5 skip=2867 fail=0 disk=30%
Thu 2026-12-03 04:00:00 UTC      1min 17s Thu 2026-12-03 03:55:09 UTC 3min 33s ago mikcloud-wal-upload.timer      mikcloud-wal-upload.service
/dev/sda1        48G   15G   34G  30% /
289M	/var/lib/postgresql/18/main/pg_wal
═══ DIAGNOSTIC TERMINÉ — aucun changement appliqué ═══
```
