# AgentSync

[![CI](https://github.com/Omeraydognn/AgentSync/actions/workflows/ci.yml/badge.svg)](https://github.com/Omeraydognn/AgentSync/actions/workflows/ci.yml)
[![Release](https://img.shields.io/github/v/release/Omeraydognn/AgentSync)](https://github.com/Omeraydognn/AgentSync/releases/latest)
[![License: MIT](https://img.shields.io/badge/license-MIT-blue.svg)](LICENSE)

**Aynı depo üzerinde çalışan insanlar ve yapay zekâ kodlama ajanları için anlık ekip çalışması.**

*[English README](README.md)*

Bir dosyayı kaydettiğinizde değişiklik, kısa bir an sonra ekip arkadaşlarınızın diskinde olur: commit, push, pull gerekmez. Bir ajan bir fonksiyonu değiştirmeden önce onu kilitleyebilir; böylece iki ajan aynı kodu aynı anda baştan yazmaz. Her şey sizin bilgisayarınızda şifrelenir, aradaki sunucu kodunuzu okuyamaz.

Claude Code, Cursor, GitHub Copilot, Windsurf, Codex, Gemini CLI, Antigravity, Cline ve Roo Code ile çalışır. Yalnızca editör kullananlar için de aynı şekilde işe yarar.

**İçindekiler:** [Ne işe yarar](#ne-işe-yarar) · [Hızlı başlangıç](#hızlı-başlangıç) · [Günlük kullanım](#günlük-kullanım) · [Takım haritası](#kimin-ajanı-ne-yapıyor) · [Çakışmalar](#iki-kişi-aynı-yeri-değiştirirse) · [Ne eşitlenir](#ne-eşitlenir-ne-eşitlenmez) · [Güvenlik](#güvenlik-ve-gizlilik) · [Kendi sunucunuz](#kendi-sunucunuzu-çalıştırın) · [Kapasite](#kaç-kişiyi-kaldırır) · [Sorun giderme](#sorun-giderme)

## Ne işe yarar

| AgentSync olmadan | AgentSync ile |
|---|---|
| Arkadaşınızın işini commit ve push yaptıktan sonra görürsünüz. | Kaydettiği anda görürsünüz. |
| İki ajan aynı fonksiyonu baştan yazar, birinin işi birleştirmede çöpe gider. | İkinci ajan o fonksiyonda kimin, neden çalıştığını ve nelerin boş olduğunu öğrenir. |
| Çakışmalar günler sonra ortaya çıkar. | Saniyeler içinde, iki taraf da ne yaptığını hatırlarken görünür. |

AgentSync **git'in yerine geçmez**. Yarım kalmış işi paylaşır; commit, push ve kod incelemesi her zamanki gibi sürer.

Tek bir program bütün işleri yapar: arka plandaki *daemon* (eşitleme servisi), ajanın konuştuğu *MCP sunucusu*, bilgisayarları buluşturan *sunucu* ve komut satırı.

## Hızlı başlangıç

Gereken tek şey, ekipteki herkesin klonladığı bir git deposu.

### 1. Bir kişi odayı kurar

Bunu **proje klasörünüzün içinde** çalıştırın.

macOS ve Linux:

```bash
curl -fsSL https://raw.githubusercontent.com/Omeraydognn/AgentSync/main/scripts/install.sh | bash
```

Windows (PowerShell):

```powershell
irm https://raw.githubusercontent.com/Omeraydognn/AgentSync/main/scripts/install.ps1 | iex
```

Bu komut `agentsync`'i yönetici yetkisi istemeden kurar, bulduğu ajanları ayarlar, arka plan servisini başlatır ve `ASYNC-7K4M-9P2X-Q8R3-T5V2` gibi bir **davet kodu** verir.

> Davet koduna sahip olan herkes eşitlenen dosyaları okuyup değiştirebilir. Kodu şifre gibi, özelden gönderin.

### 2. Diğerleri katılır

Bunu **aynı projenin kendi klonunuzun** içinde, aynı dalda (branch) çalıştırın.

macOS ve Linux:

```bash
curl -fsSL https://raw.githubusercontent.com/Omeraydognn/AgentSync/main/scripts/install.sh | bash -s -- ASYNC-7K4M-9P2X-Q8R3-T5V2
```

Windows (PowerShell):

```powershell
$env:AGENTSYNC_CODE = "ASYNC-7K4M-9P2X-Q8R3-T5V2"; irm https://raw.githubusercontent.com/Omeraydognn/AgentSync/main/scripts/install.ps1 | iex
```

`agentsync` zaten kuruluysa her sistemde şu yeterli:

```bash
agentsync join ASYNC-7K4M-9P2X-Q8R3-T5V2
```

### 3. Çalıştığını kontrol edin

```bash
agentsync status
```

`[CONNECTED]` ve `Peers: 2` (veya fazlası) görüyorsanız aynı odadasınız. Bir dosyayı değiştirip kaydedin ve diğer bilgisayarda bakın.

Yeni araçları görmesi için ajanınızı bir kez yeniden başlatın ya da penceresini yenileyin.

## Günlük kullanım

Yapmanız gereken bir şey yok. Servis arka planda çalışır; çalışmıyorsa ajanınız başlatır.

| Komut | Ne yapar |
|---|---|
| `agentsync status` | Bağlantı, ekip, kilitler, çakışmalar, gönderilmemiş değişiklikler |
| `agentsync code` | Davet kodunu tekrar gösterir |
| `agentsync doctor` | Bütün kurulumu denetler, sorunu söyler |
| `agentsync map` | [Takım haritasını](#kimin-ajanı-ne-yapıyor) tarayıcınızda açar |
| `agentsync activity on` | Ajanınızın ne yaptığını ekibinize gösterir; `off` durdurur |
| `agentsync logs` | Servisin son yaptıkları |
| `agentsync stop` | Bu projede eşitlemeyi durdurur |
| `agentsync init` | Yeniden başlatır; yeni kurulan ajanları da ayarlar |
| `agentsync unlock` | Çöken bir ajandan kalan kilitleri açar |
| `agentsync create` | **Yeni** bir oda kurar (örneğin ekipten biri ayrıldığında) |

Bilgisayar yeniden başladığında eşitleme, ajanınız açılınca ya da `agentsync init` çalıştırınca devam eder.

**Dallar.** Her git dalı ayrı bir odadır. Dal değiştirdiğinizde AgentSync odayı kendisi değiştirir; bir daldan diğerine hiçbir şey sızmaz. `git pull`, `merge`, `rebase` ve `checkout` ile değişen dosyalar gönderilmez, arkadaşlarınız onları git'ten alır.

**Çevrimdışı.** Çalışmaya devam edin, isterseniz bilgisayarı yeniden başlatın. Bağlantı gelince değişiklikleriniz gönderilir, kaçırdıklarınız size ulaşır.

### Ajanın kullandığı araçlar

| Araç | Amacı |
|---|---|
| `workspace_pulse` | Kim burada, ne kilitli, son ne değişti |
| `acquire_symbol_lock` | Fonksiyonu, sınıfı ya da dosyayı değiştirmeden önce kilitler. Doluysa kimin, neden kilitlediğini ve boş olanları söyler |
| `release_symbol_lock` | Biten işi tek satırlık özetle gönderir, kilidi açar |
| `pull_peer_context` | Bir dosyadaki son değişiklikler |
| `resolve_shadow_conflict` | Çakışmayı çözer |

Ajan bir dosyada kilit tuttuğu sürece yarım kalan değişiklikler gönderilmez; sonuç, kilit açılınca gider. Kilitler en fazla on dakika sonra kendiliğinden biter.

Kilitler, talimata uyan ajanlar arasındaki bir anlaşmadır. Kimsenin dosyayı elle değiştirmesini engellemez; o durumu aşağıdaki birleştirme çözer.

## Kimin ajanı ne yapıyor

```bash
agentsync map
```

![Takım haritası: iki kişi, ajanlarının üzerinde çalıştığı dosyalar ve olanların listesi](docs/images/team-map.jpg)

<sub>Küçük bir projenin iki kopyası ve iki gerçek Claude Code oturumuyla yapılan denemeden.</sub>

Bu komut bilgisayarınızda canlı bir sayfa açar. Odadaki herkesin bir kazanı vardır, üzerinde çalışılan her dosya aradaki bir karttır; bir ajan dosyayı okuduğunda ya da değiştirdiğinde robotu o dosyaya yürür. Birden çok kişinin üzerinde olduğu dosyalar sarı çerçeve alır. Yanda gerekçeleriyle kilitler, bekleyen çakışmalar ve son olanlar görünür. Sayfa, tarayıcınızın diline göre Türkçe ya da İngilizcedir.

Değişiklikler, kilitler ve çakışmalar bütün ajanlar için görünür. Ajanın *arada ne okuduğu ve ne yaptığı* ise yalnızca sahibi izin verirse gösterilir. Herkes buna kendisi karar verir:

```bash
agentsync activity on
```

| Ekibiniz görür | Hiç görmez |
|---|---|
| Ajanınızın hangi dosyaları okuyup değiştirdiği, kaç satır olduğu | Komutlar, arama terimleri, web adresleri, istemler, dosya içerikleri |
| Arama yaptığı, komut çalıştırdığı, web'e baktığı ya da yardımcı başlattığı (yalnızca *yaptığı*) | Git'in yok saydığı, proje dışındaki ve hiç eşitlenmeyen dosyaların adları |
| Çalıştığı, sizi beklediği ya da bitirdiği | `agentsync activity off` sonrasında olan hiçbir şey |

- **Claude Code** ile çalışır. Komut, `.claude/settings.local.json` dosyasına [hook](https://code.claude.com/docs/en/hooks) ekler; oradaki diğer ayarlarınıza dokunmaz. Diğer ajanlardan henüz böyle bilgi gelmiyor, onların yalnızca değişiklikleri ve kilitleri görünür.
- Kodunuz gibi şifrelenir, diske yazılmaz, bağlantınız kesilince silinir. Davet kodu ya da parola gerektirir.
- Sunucuda AgentSync 1.6 veya sonrası olmalı. 1.5 sunucuda harita yine değişiklikleri, kilitleri ve çakışmaları gösterir.
- Paylaşım yapmayan arkadaşınız boşta gibi değil, "paylaşmıyor" diye görünür.

Haritanın görünümü, tek bilgisayardaki ajanlar için böyle bir harita çizen [Clue](https://github.com/justbiar/clue) projesinden (justbiar, MIT) gelir.

## İki kişi aynı yeri değiştirirse

1. **Dosyanın farklı yerleri:** iki değişiklik de korunur. AgentSync git gibi üç yönlü birleştirme yapar, ayrıştırabildiği dillerde ayrıca fonksiyon bazında birleştirir. Sonuç geçerli kod olmuyorsa çakışma sayılır.
2. **Aynı satırlar:** kimsenin dosyasına dokunulmaz. Diğer sürüm `.agentsync/shadows/` içine konur; `agentsync status` ve ajanın `workspace_pulse` aracı bunu bildirir. Ajanınızdan `resolve_shadow_conflict` ile çözmesini isteyin:
   - `keep_local`: benimki geçerli olsun ve ekibe gönderilsin
   - `accept_remote`: onunki geçerli olsun (benimki `.agentsync/trash/` içinde saklanır)
   - `mark_merged`: ikisini elle birleştirdim
3. **Biri değiştirdi, diğeri sildi:** değişiklik kazanır. Bir arkadaşınızın sildiği her dosyanın kopyası önce `.agentsync/trash/` içine alınır.

Fonksiyon bazında birleştirilen diller: Go, Python, JavaScript, TypeScript, TSX, Java, C, C++, C#, Rust, Ruby, PHP. Diğer metin dosyaları satır bazında birleştirilir. İkili dosyalar eşitlenir ama birleştirilemez.

## Ne eşitlenir, ne eşitlenmez

Eşitlenenler: projenizde git'in yok saymadığı dosyalar.

Hiçbir yönde eşitlenmeyenler:

- `.gitignore` içindeki her şey
- sırlar: `.env*` (`.env.example` gibi örnekler hariç), özel anahtarlar, `.npmrc`, `.netrc`, `credentials.json` ve benzerleri
- araçlara komut çalıştıran ayarlar: `.vscode/`, `.idea/`, `.husky/`, `.claude/`, `.cursor/`, `.mcp.json` ve benzerleri. Bir arkadaşınızın bilgisayarı bu yolla sizinkinde program başlatamamalı
- `node_modules`, `vendor`, `dist`, `build`, `target`, `.next`, `venv`, `__pycache__`
- 1 MiB'tan büyük dosyalar ve sembolik bağlantılar

Bilmeniz gerekenler:

- **Satır sonları** Windows ile Mac ya da Linux arasında farklı olabilir. Var olan her dosya sizin bilgisayarınızdaki satır sonlarını korur, yalnızca satır sonunu değiştirmek gönderilmez. Yeni dosyalar, oluşturan kişinin satır sonlarıyla gelir.
- **Servis kapalıyken** yapılan değişiklikler, servis yeniden açılınca gönderilir. O arada commit ettiğiniz ya da pull ile aldığınız işler bunun dışındadır; arkadaşlarınız onları git'ten alır.
- `git stash` ve `git checkout -- dosya` dosyaları editör gibi değiştirir, bu yüzden eşitlenir.
- Sonradan katılan kişi, sunucunun hâlâ hatırladığı değişiklikleri alır. Katılmadan önce `git pull` yapın.

`init` hangi ajan için hangi dosyayı yazar: [İngilizce README'deki tablo](README.md#supported-ai-agents). MCP dosyaları sizin bilgisayarınızdaki program yolunu içerir, commit etmeyin; herkes kendisininkini `agentsync join` ile alır. Ev klasörünüze dokunulmasın isterseniz `--local-only` ekleyin.

## Güvenlik ve gizlilik

- **Uçtan uca şifreleme.** Dosya içerikleri ve farklar, davet kodundan (80 rastgele bit) türetilen anahtarla bilgisayarınızda AES-256-GCM ile şifrelenir. Davet kodu sunucuya hiç gönderilmez. Odanızın anahtarıyla şifrelenmemiş değişiklikler reddedilir; yani sunucu size kod da yerleştiremez.
- **Sunucunun görebildikleri:** dosya yolları, değişen fonksiyonların adları, özetler ve kilit gerekçeleri, görünen adlar, bilgisayar ve dal adları, zamanlar, boyutlar. Paylaşırsanız ajan hareketleri şifrelidir; sunucu yalnızca paylaştığınızı ve zamanını görür. Bu size fazlaysa [kendi sunucunuzu](#kendi-sunucunuzu-çalıştırın) kullanın.
- **Tek anahtar davet kodudur.** Ona sahip olan herkes tam üyedir. Birini çıkarmak için `agentsync create` ile yeni oda kurup yeni kodu paylaşın. `create` ve `join` komutlarına `--key "bir parola"` eklerseniz, sızan davet kodu tek başına kodu okumaya yetmez.
- Davet kodu, yalnızca sizin okuyabildiğiniz ve git'in yok saydığı `.agentsync/config.json` dosyasında durur.
- Odaya, depoya push yetkisi gibi davranın: üyeler kaynak dosyalarınızı değiştirebilir ve siz o kodu büyük olasılıkla çalıştırırsınız.

Ayrıntılar ve güvenlik açığı bildirimi: [SECURITY.md](SECURITY.md) (İngilizce).

## Kendi sunucunuzu çalıştırın

AgentSync, hemen deneyebilmeniz için varsayılan olarak küçük bir ortak sunucu kullanır. Bu sunucu ücretsiz bir planda, **hiçbir erişilebilirlik garantisi olmadan** çalışır. Gerçek işlerde, hele büyük ekiplerde kendi sunucunuzu kurun; program aynıdır.

```bash
export AGENTSYNC_TOKEN="$(openssl rand -hex 32)"
docker compose up -d
```

Docker olmadan:

```bash
AGENTSYNC_TOKEN="uzun rastgele bir metin" agentsync server --listen :8765
```

Sonra odayı bu sunucuda kurun. Arkadaşlarınızın çalıştıracağı komutu `agentsync code` yazar:

```bash
agentsync create --server wss://sync.example.com --token "uzun rastgele bir metin"
```

İnternete açık bir sunucunun önüne TLS'li bir ters vekil (reverse proxy) koyun. Caddy, nginx, Kubernetes, Fly.io ve Render örnekleri ile kapasite hesabı: [docs/self-hosting.md](docs/self-hosting.md) (İngilizce).

## Kaç kişiyi kaldırır

[`tools/loadtest`](tools/loadtest/main.go) ile ölçüldü. Araç gerçek WebSocket bağlantıları açar ve her istemcinin her değişikliği tam bir kez ve sırayla aldığını denetler. Sunucu ve bütün istemciler tek bir dizüstü bilgisayardaydı (Apple M4, 10 çekirdek); değişiklik başına 4 KB, ölçüm başına 18 saniye:

| 1000 istemci... | Gönderilen | Ulaşan | Gecikme p50 / p99 |
|---|---|---|---|
| tek odada, saniyede 20 değişiklik | 359 | 358.641 / 358.641 | 7,9 ms / 15,6 ms |
| 100 odada, toplam saniyede 500 değişiklik | 8.923 | 80.307 / 80.307 | 0,6 ms / 1,6 ms |
| tek odada, saniyede 20 değişiklik, her saniye yaklaşık 20 bağlantı koparılarak | 359 | 358.641 / 358.641 | 7,2 ms / 16,6 ms |

Sunucu en fazla 184 MB bellek kullandı.

Bu ölçüm sunucuyu yerel makinede sınar, internet bağlantınızı değil. Trafik, kişi sayısı ile etkinliğin çarpımı kadar büyür: 1000 kişilik odada 4 KB'lık tek bir değişiklik, sunucunun 4 MB göndermesi demektir. Ölçümü `make loadtest` ile tekrarlayabilirsiniz.

Büyük ekipler genelde birçok dalda çalışır; her dal ayrı oda olduğu için gerçek odalar çok daha küçüktür.

## Sorun giderme

Önce `agentsync doctor` ve `agentsync status` çalıştırın.

| Sorun | Çözüm |
|---|---|
| Diğerleri bağlı ama `Peers: 1` görünüyor | Davet kodunu (`agentsync code`) ve dalı (`git branch`) karşılaştırın; ikisi de aynı olmalı. |
| `DISCONNECTED` | Nedeni `status` çıktısında *Last error* satırında. Çalışmaya devam edin, değişiklikler sonra gönderilir. |
| `Code is NOT exchanged with ...` | Adı geçen arkadaşlarınız 1.5'ten eski sürüm kullanıyor. Kurulum komutunu tekrar çalıştırmaları gerekir. |
| `the server runs an older agentsync version` | Önce sunucuyu, sonra istemcileri güncelleyin. |
| `cannot read a change ...` | Arkadaşınızın `--key` parolası farklı ya da sürümü 1.5'ten eski. Odadaki herkeste 1.5 veya üstü olmalı. |
| Bir dosya gelmiyor | `.gitignore` içinde mi, 1 MiB'tan büyük mü, [yukarıdaki listede](#ne-eşitlenir-ne-eşitlenmez) mi? Gönderen o dosyada kilit mi tutuyor? |
| Linux: `cannot watch ...` | `sudo sysctl fs.inotify.max_user_watches=524288` |
| *Some changes ... are no longer available* | Sunucunun hatırladığından uzun süre çevrimdışıydınız. İşinizi commit edin ya da stash'leyin, sonra `git pull`. |
| Haritada bir arkadaşınız için *hareketlerini paylaşmıyor* yazıyor | O kişinin `agentsync activity on` çalıştırması gerekir. |
| Paylaşım açık ama haritada bir şey yok | Claude Code'u bir kez yeniden başlatın. Ayarı `agentsync activity status` gösterir. |
| Bir dosya kayboldu | `.agentsync/trash/` klasörüne bakın. |

**Güncelleme:** kurulum komutunu tekrar çalıştırın. **Kaldırma:** `agentsync stop`, ardından projedeki `.agentsync/` klasörünü ve `agentsync` programını silin.

## Katkı

Hata bildirimleri ve pull request'ler memnuniyetle karşılanır. Yeni bir dil ya da ajan eklemek tek dosyalık iştir: [CONTRIBUTING.md](CONTRIBUTING.md) (İngilizce).

## Lisans

[MIT](LICENSE). Takım haritasında Clue'nun çizimleri kullanılır: [THIRD_PARTY_LICENSES.md](THIRD_PARTY_LICENSES.md).
