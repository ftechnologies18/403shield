# wal-quota — dernier diagnostic automatique

- Mesuré : 2026-11-29T13:32:23Z
- Run : https://github.com/ftechnologies18/403shield/actions/runs/46267875753
- Lecture : git fetch + docs/ops/wal-quota-latest.md (aucune API REST requise, N°297)

```text
═══ N°296 — wal-quota : diagnostic bucket mikcloud-wal ═══
═══ 1. Bucket (source de vérité) ═══
objets: 10810 · total: 7.95 Go (plafond gratuit: 10 Go)
basebackup: 8 objets · 83 Mo
WAL: 10802 objets · 8063 Mo
upload le plus ancien: 2026-11-22T00:00:24.349000+00:00 · plus récent: 2026-11-29T13:30:27.961000+00:00
--- policy lifecycle active ---
[{"action":"DELETE","is-enabled":true,"name":"expire-7d","object-name-filter":null,"target":"objects","time-amount":7,"time-unit":"DAYS"}]
═══ 2. Production WAL réelle (mesure 60 s) ═══
WAL brut mesuré: 15.73 Mo/min ≈ 22.1 Go/jour BRUT
--- réglages WAL actuels ---
archive_mode | on | 
archive_timeout | 60 | s
checkpoint_completion_target | 0.9 | 
checkpoint_timeout | 900 | s
max_wal_size | 4096 | MB
wal_compression | zstd | 
wal_segment_size | 16777216 | B
--- pg_stat_archiver ---
archivés=73708 échecs=0 dernier_ok=2026-11-29 13:32:08.169832+00 dernier_ko=—
═══ 3. Top tables réécrites (upd | hot | dead | table | taille) ═══
2130541 | 2124825 | 176 | devices | 512 kB
1076658 | 1076023 | 38 | routers | 520 kB
1057745 | 1056986 | 321 | line_quality | 1016 kB
1030203 | 1007664 | 1067 | hotspot_users | 4104 kB
921838 | 875780 | 138 | sessions | 232 kB
834110 | 834110 | 20 | health_checkpoint | 64 kB
359285 | 413 | 178 | commands | 7736 kB
145864 | 139411 | 9 | traffic | 344 kB
96253 | 96244 | 15 | settings | 704 kB
65279 | 65248 | 49 | volume_days | 248 kB
3791 | 3789 | 13 | vpn_peers | 96 kB
143 | 143 | 12 | admin_users | 80 kB
═══ 4. pg_stat_statements — top émetteurs WAL cumulés ═══
pg_stat_statements indisponible
═══ 5. Local / timers / disque ═══
WAL local en attente d'upload: 2880 fichiers
last_run=2026-11-29T13:30:28Z
new=5 skip=2878 fail=0 disk=31%
Sun 2026-11-29 13:35:00 UTC 2min 39s Sun 2026-11-29 13:30:09 UTC 2min 11s ago mikcloud-wal-upload.timer      mikcloud-wal-upload.service
/dev/sda1        48G   15G   34G  31% /
289M	/var/lib/postgresql/18/main/pg_wal
═══ DIAGNOSTIC TERMINÉ — aucun changement appliqué ═══
```
