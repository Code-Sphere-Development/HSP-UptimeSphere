# HSP-UptimeSphere

UptimeSphere-Plugin für HomeSphere. Es bringt eine selbst betriebene [UptimeSphere](https://github.com/Code-Sphere-Development/UptimeSphere)-Instanz
nach HomeSphere: ein Gerät je Monitor, das Dashboard der Instanz als Sensoren und ein Ereignis bei jedem Statuswechsel, das
Automationen und Benachrichtigungen auslösen kann. Plugin-ID: `uptimesphere`. Das Plugin ist die Portierung der
[Home-Assistant-Integration](https://github.com/Code-Sphere-Development/UptimeSphere-HomeAssistant).

Das Plugin **liest nur**. Es pausiert, startet oder prüft nie einen Monitor (es sendet ausschließlich `GET`).

## Was es kann

### Je Monitor ein Gerät

Der Name des Geräts ist der Name des Monitors, die stabile Kennung ist die Monitor-ID (`monitor-<id>`).

| Fähigkeit | Wert | Hinweis |
|---|---|---|
| **Erreichbar** | Binärsensor | an bei `up` und `warning`, aus bei `down`; **unbekannt** bei pausiert, Wartung, ausstehend und unbekannt, nie ein falsches „aus“ |
| **Status** | Textsensor | die sieben Zustände als Rohwerte (`unknown`, `pending`, `up`, `down`, `warning`, `paused`, `maintenance`), angezeigt als Text in der Systemsprache; Tags, Ort, Ziel, Typ und Intervall als Attribute |
| **Statusänderung** | Ereignis | siehe unten |
| **Letzte Prüfung** | Zeitpunkt | |
| **Antwortzeit** | ms | aus der jüngsten Prüfung |
| **Uptime 24 h** | Prozent | |
| **Nächste Prüfung**, **Uptime 7 / 30 / 90 / 365 Tage** | | **standardmäßig abgeschaltet** (Verwaltung → Geräte einschalten) |
| **SSL-Zertifikat läuft ab in** | Tage | nur bei `https`-Monitoren, standardmäßig abgeschaltet |
| **Letzter Fehler** | Text | Fehlertext der jüngsten Prüfung, leer ohne Fehler (sonst als Problem markiert) |
| **HTTP-Status** | Zahl | nur bei `http`/`https`, standardmäßig abgeschaltet |
| **SSL-Zertifikat gültig bis**, **SSL-Aussteller** | Zeitpunkt, Text | nur bei `https`; der Aussteller ist standardmäßig abgeschaltet |
| **Ziel**, **Standort**, **Prüfintervall** (s), **Monitor-Typ** | Text bzw. Zahl | nur, was die API liefert; standardmäßig abgeschaltet |

Das Ziel (`target`) ist bei http/https die URL, bei Host-Monitoren `host:port`. Die rohe Konfiguration eines Monitors (Header,
Zugangsdaten) gibt das Plugin nie weiter, und Zugangsdaten in einer Monitor-URL werden entfernt.

### Ein Gerät für die Instanz

„UptimeSphere (host)“ mit **Monitore gesamt / online / offline / mit Warnung**, **SSL läuft bald ab**, **Mittlere Antwortzeit**
und dem Binärsensor **Monitor ausgefallen** (an, solange mindestens ein Monitor ausgefallen ist).

### Monitore kommen und gehen

Ein neuer Monitor in UptimeSphere wird beim nächsten Abruf als Gerät angelegt. Ein Monitor, der in **zwei aufeinanderfolgenden**
Abrufen fehlt, wird entfernt; ein einzelner unvollständiger Abruf löscht also nichts. Umbenennen und geänderte Tags, Ort oder
Ziel werden beim nächsten Abruf übernommen.

## Ereignis „Statusänderung“

Jeder Statuswechsel eines Monitors setzt das Ereignis seiner Fähigkeit **Statusänderung**. Der **Ereignisname ist der neue
Status**: `down`, `up`, `warning`, `paused` oder `maintenance`. Im gemeldeten Zustand stehen zusätzlich `old_status`,
`new_status`, `monitor_id`, `name`, `type` und `last_checked_at`.

- Übergänge von oder nach `pending` und `unknown` werden **nicht** gemeldet: UptimeSphere läuft bei jedem Wiederholungsversuch
  durch diese Zustände, ein Ausfall würde sonst vier Meldungen erzeugen. Folge, wie in der Home-Assistant-Integration: Ein
  Ausfall, der nur über `pending` erreicht und wieder verlassen wird (`up → pending → down`), löst kein Ereignis aus.
- Der erste Abruf nach dem Start setzt nur den Ausgangsstand. Ein Neustart erzeugt daher keine Ereignisse, und ein neuer
  Monitor hat sich nicht „geändert“.
- Erkannt wird ein Wechsel erst beim nächsten Abruf, also bis zu ein Abfrageintervall später (UptimeSphere hat keinen
  Push-Kanal). Wechselt ein Monitor zwischen zwei Abrufen hin und zurück, bleibt das unbemerkt.

### Beispiel: Benachrichtigung bei Ausfall

Das Plugin sendet selbst keine Benachrichtigung (die Einstellung „Benachrichtigungsdienst“ der Home-Assistant-Integration gibt
es nicht): Dafür baut man in HomeSphere eine Automation.

1. **Verwaltung → Automationen → Neue Ereignisregel.**
2. Auslöser: das **Ereignis** (Taste) der Fähigkeit **Statusänderung** des Monitors, Ereignis `down`. Für mehrere Monitore
   je Monitor einen Auslöser hinzufügen, oder dieselbe Regel für `up` ergänzen, um auch die Entwarnung zu melden.
3. Aktion: **Benachrichtigen** an die gewünschten Personen, z. B. „Website ist ausgefallen“.

Wer nicht je Monitor einen Auslöser anlegen will, nutzt den Binärsensor **Monitor ausgefallen** der Instanz als Zustandsauslöser
(„an“): Er meldet den Ausfall irgendeines Monitors.

## Installation

In HomeSphere unter **Verwaltung → Erweiterungen → Plugins → Von GitHub installieren** die Repo-URL
`https://github.com/Code-Sphere-Development/HSP-UptimeSphere` eintragen. HomeSphere lädt das Paket des neuesten Releases für die
eigene Plattform (linux/amd64, linux/arm64 oder darwin/arm64 für die Entwicklung auf dem Mac), installiert es deaktiviert und sucht
danach alle 6 Stunden nach neuen Releases. Die Pakete sind nicht signiert: nur aus diesem Repo installieren.

## Einrichtung

1. In UptimeSphere unter **API-Tokens** (`/tokens`) einen Token erzeugen.
2. In der Verwaltung unter Plugins → UptimeSphere konfigurieren und aktivieren (Optionen siehe unten).

Beim Start wird der Token über `GET /api/v1/user` geprüft, wie im Einrichtungsdialog der Home-Assistant-Integration. Lehnt
UptimeSphere ihn ab (HTTP 401), steht das im Status des Plugins als „authentication failed“, alles ist „nicht verfügbar“ (Grund
`auth_failed`), und das Plugin prüft beim nächsten Intervall erneut. Antwortet UptimeSphere mit 403 „kein Team“, ist der Token
gültig, aber dem Konto fehlt ein Team (Grund `no_team`), siehe Grenzen. Antwortet die Adresse nicht mit der UptimeSphere-API
(Login-Seite eines Reverse Proxys, falscher Host), meldet das Plugin „invalid reply“. Ein einzelner fehlgeschlagener Abruf lässt die
Werte stehen; erst der dritte in Folge macht sie nicht verfügbar.

Die Plugin-Aktionen (nur Administratoren) sind `status` (konfiguriert, verbunden, letzter Fehler im Klartext, letzte erfolgreiche
Abfrage) und `refresh` (sofort abfragen).

## Optionen

| Option | Standard | Bereich |
|---|---|---|
| `base_url`: Startadresse der Instanz, z. B. `https://uptime.example.org` | | Pflicht; Schema `http` oder `https`, ohne Zugangsdaten; Pfad und ein eingefügtes `/api/v1` werden entfernt, ein fehlendes Schema wird `https` |
| `token`: API-Token | | Pflicht (der Kern versiegelt ihn; er wird nie geloggt) |
| `verify_tls`: Zertifikat prüfen | an | nur bei selbst signiertem Zertifikat abschalten |
| `poll_seconds`: Abfrageintervall (Monitore, Dashboard) | 60 s | 30–3600 s |
| `detail_minutes`: Intervall der Detaildaten | 30 min | 5–360 min |

Das **Detailintervall** gilt für Antwortzeit, Uptime-Prozente und SSL-Ablauf. Es ist bewusst getrennt und großzügig: siehe Last.

## Last

Zwei Anfragen je Abruf decken alle Monitore (je 20 pro Seite) und das Dashboard ab. Detaildaten kosten **zwei weitere Anfragen je
Monitor** (Uptime und jüngstes Ergebnis), deshalb laufen sie auf ihrem eigenen langsamen Intervall, mit höchstens vier Monitoren
gleichzeitig. Ein neuer Monitor bekommt seine Detaildaten sofort, nicht erst nach dem Intervall.

Zwei Dinge machen die Anfragen teurer, als sie aussehen:

- `/monitors/{id}/uptime` führt serverseitig zehn `COUNT`-Abfragen aus, ein Paar je Zeitfenster.
- Jede Anfrage an `/api/v1` lässt UptimeSphere synchron CodeSphere Accounts aufrufen, um die Sitzung neu aufzulösen, weil
  Bearer-Token-Anfragen keinen Sitzungs-Cache haben.

Mit 20 Monitoren und den Standardwerten sind das 2 Anfragen je Minute plus 40 Anfragen alle 30 Minuten. Ab etwa 100 Monitoren beide
Intervalle erhöhen.

**Unterschied zur Home-Assistant-Integration:** Dort holt die Integration Detaildaten nur für Monitore, bei denen mindestens eine
Detail-Entität eingeschaltet ist. Ein Plugin erfährt nicht, welche Fähigkeiten ein Administrator abgeschaltet hat; das Plugin holt
die Detaildaten deshalb **für alle Monitore**. Wer die Last senken will, erhöht `detail_minutes`.

## Grenzen

- **Es gilt das Team, das du zuletzt in der Weboberfläche gewählt hast.** Die API kann das Team nicht wechseln
  (`POST /teams/current` gibt es nur im Browser), Monitore anderer Teams sind unsichtbar. Wer das braucht, legt für HomeSphere ein
  eigenes UptimeSphere-Konto mit nur einem Team an.
- **Ein stilles 403 nach 30 Tagen.** Jede API-Anfrage hängt an den CodeSphere-Tokens, die UptimeSphere für dein Konto speichert.
  Meldest du dich 30 Tage nicht im Browser an, läuft das Refresh-Token ab und die API antwortet 403, mit gültigem API-Token. Das Plugin
  meldet das als Grund `no_team` und im Status; den Token neu einzugeben hilft nicht, einmal anmelden schon.
- **Nur Abfragen.** UptimeSphere hat keinen Push- oder WebSocket-Kanal; eine Änderung fällt erst beim nächsten Abruf auf.
- **Heartbeat-Monitore zeigen kein „letzter Heartbeat“.** Das Feld gibt es auf dem Server, aber nicht in der Monitor-API.
- **Nur lesend.** Kein Pausieren, Fortsetzen, keine Wartungsfenster, keine erzwungene Prüfung.
- **Der Token** liegt, wie jede Zugangsangabe eines Plugins, im Konfigurationsspeicher des Kerns. Ein eigener Token für HomeSphere
  lässt sich unter `/tokens` widerrufen, falls der Rechner kompromittiert wird.
- **Die Attribute des Status-Sensors** (Tags, Ort, Ziel, Intervall) gehören zur Fähigkeit, nicht zum Zustand: Sie werden bei einer
  Änderung neu gemeldet, nicht mit jedem Abruf.

## Sicherheit

Der Token steht nur im Header `Authorization` und weder in Fehlern noch in Logs noch in Werten; Antworttexte werden nie geloggt. Jeder
Aufruf hat eine Zeitgrenze (15 s) und beachtet die Frist des Abrufs; Antworten über 4 MiB werden abgewiesen, Weiterleitungen nicht
verfolgt (der Token soll nicht weiterwandern). `http://` ist unverschlüsselt: im Heimnetz vertretbar, sonst `https://` verwenden.
TLS-Zertifikate werden geprüft, außer `verify_tls` ist abgeschaltet.

## Entwicklung

```bash
make test                                   # go test ./...
make check SMARTHOME=/pfad/zu/smarthome     # baut und lässt den Kern das Paket prüfen (market pack)
make package SMARTHOME=/pfad/zu/smarthome   # dist/uptimesphere-<version>-<os>-<arch>.tar.gz
```

Lokal baut das Plugin gegen das SDK in einem Checkout von HomeSphere. Dafür eine `go.work` anlegen (sie ist nicht im Repo):

```
go 1.27

use .

replace github.com/Code-Sphere-Development/HomeSphere/sdk/go => /pfad/zu/HomeSphere/sdk/go
```

Die Tests laufen gegen einen `httptest`-Fake von UptimeSphere (Antworten nach den Fixtures der Home-Assistant-Integration), nie
gegen einen echten Server.

## Release

1. Version in `plugin/plugin.yaml` erhöhen und committen.
2. Tag `v<version>` setzen und pushen (`git tag v0.1.0 && git push origin v0.1.0`).
3. Der Workflow `.github/workflows/release.yml` prüft, dass der Tag zur Version passt, baut den Kern (für `market pack`) aus dem
   öffentlichen HomeSphere-Repo, testet, paketiert für linux/amd64, linux/arm64 und darwin/arm64 und legt das GitHub-Release mit den
   Paketen an. Der Release baut gegen das SDK auf `main` von HomeSphere, nicht gegen den in `go.mod` festgehaltenen Stand.
4. HomeSphere erkennt das neue Release beim nächsten Abgleich; aktualisiert wird auf Klick.
