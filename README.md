# rtools

Rychlý diagnostický, auditovací a zálohovací CLI nástroj pro lokální Git repozitáře v `~/repos`, napsaný v čistém Go (nulové externí závislosti, paralelní zpracování přes goroutines).

## Použití

```bash
rtools                        # Přehledová tabulka všech repozitářů v ~/repos
rtools --fetch                # Nejprve paralelně provede git fetch --all --prune
rtools <repo>                 # Detailní audit repozitáře, detekce stacku a doporučené kroky
rtools --bundle <repo|--all>  # Záloha do .bundle souboru (~/Documents/backup/git-bundles)
rtools --scan-secrets <repo>  # Bezpečnostní audit historie před publikací na GitHub
```

Volitelné přepínače:
- `--fetch` — paralelní `git fetch --all --prune` napříč repozitáři před vyhodnocením
- `--json` — strojově čitelný JSON výstup pro přehled i detail
- `--no-color` — vypnutí ANSI barev (automaticky respektuje i `NO_COLOR` a non-TTY)
- `--dir <cesta>` — přepsání cesty k repozitářům (příp. přes env `RTOOLS_REPOS_DIR`, `RTOOLS_BUNDLE_DIR`)

## Build a instalace

```bash
make build    # Sestaví binárku ./rtools
make install  # Sestaví a nainstaluje do ~/.local/bin/rtools
make test     # Spustí unit testy s race detectorem
```
