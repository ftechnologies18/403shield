# wal-quota — dernier diagnostic automatique

- Mesuré : 2026-11-30T15:42:28Z
- Run : https://github.com/ftechnologies18/403shield/actions/runs/46453178097
- Lecture : git fetch + docs/ops/wal-quota-latest.md (aucune API REST requise, N°297)

```text
═══ N°296 — wal-quota : diagnostic bucket mikcloud-wal ═══
═══ 1. Bucket (source de vérité) ═══
objets: 10939 · total: 8.13 Go (plafond gratuit: 10 Go)
basebackup: 8 objets · 84 Mo
WAL: 10931 objets · 8245 Mo
upload le plus ancien: 2026-11-23T00:00:25.174000+00:00 · plus récent: 2026-11-30T15:40:28.168000+00:00
--- policy lifecycle active ---
[{"action":"DELETE","is-enabled":true,"name":"expire-7d","object-name-filter":null,"target":"objects","time-amount":7,"time-unit":"DAYS"}]
═══ 2. Production WAL réelle (mesure 60 s) ═══
WAL brut mesuré: 15.75 Mo/min ≈ 22.1 Go/jour BRUT
--- réglages WAL actuels ---
archive_mode | on | 
archive_timeout | 60 | s
checkpoint_completion_target | 0.9 | 
checkpoint_timeout | 900 | s
max_wal_size | 4096 | MB
wal_compression | zstd | 
wal_segment_size | 16777216 | B
--- pg_stat_archiver ---
archivés=75277 échecs=0 dernier_ok=2026-11-30 15:41:55.259247+00 dernier_ko=—
═══ 3. Top tables réécrites (upd | hot | dead | table | taille) ═══
2191525 | 2185748 | 178 | devices | 512 kB
1101481 | 1100846 | 38 | routers | 1168 kB
1081309 | 1080533 | 359 | line_quality | 1016 kB
1066281 | 1042941 | 613 | hotspot_users | 4168 kB
954681 | 906070 | 43 | sessions | 224 kB
852746 | 852746 | 26 | health_checkpoint | 64 kB
367858 | 417 | 335 | commands | 7888 kB
149025 | 142431 | 19 | traffic | 376 kB
98430 | 98421 | 17 | settings | 704 kB
66598 | 66565 | 41 | volume_days | 248 kB
3860 | 3858 | 10 | vpn_peers | 96 kB
143 | 143 | 12 | admin_users | 80 kB
═══ 4. pg_stat_statements — top émetteurs WAL cumulés ═══
pg_stat_statements indisponible
═══ 5. Local / timers / disque ═══
WAL local en attente d'upload: 2880 fichiers
last_run=2026-11-30T15:40:28Z
new=5 skip=2878 fail=0 disk=31%
Mon 2026-11-30 15:45:00 UTC 2min 33s Mon 2026-11-30 15:40:09 UTC  2min 17s ago mikcloud-wal-upload.timer      mikcloud-wal-upload.service
/dev/sda1        48G   15G   34G  31% /
289M	/var/lib/postgresql/18/main/pg_wal
═══ DIAGNOSTIC TERMINÉ — aucun changement appliqué ═══
```
