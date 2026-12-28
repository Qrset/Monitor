# Monitor

Sitelerinizin HTTP durumunu ve sunucunun işlemci, bellek ve disk kullanımını parolalı bir yönetici sayfasında gösteren küçük bir servis. Tek bir Go dosyası olarak derlenir; veritabanı, Node veya başka bir bağımlılık istemez. Linux'ta çalışır.

## Neler gösterir

- **Durum:** Sayfanın üstündeki bant tek cümleyle sonucu söyler. Yeşil her şeyin yolunda olduğunu, sarı bir uyarı bulunduğunu, kırmızı ise hemen bakılması gerektiğini gösterir.
- **Siteler:** HTTP kodu, yanıt süresi ve geçmişi, erişim yüzdesi, SSL sertifikasının kalan günü.
- **Sunucu:** İşlemci ve bellek grafikleri, disk doluluğu, yük ortalaması.
- **Kesintiler:** Son 24 saatteki kesintilerin başlangıcı, süresi ve nedeni.
- **Kayıtlar:** Ne zaman ne olduğunun düz cümlelerle listesi. Örneğin "API çalışmıyor: Zaman aşımı" veya "API yeniden çalışıyor, 9 dk kapalı kaldı". Yönetici girişleri ve parola deneyen adreslerin engellenmesi de burada görünür. Son 1000 kayıt dosyada saklanır.

Site ve sunucu olayları isterseniz [Telegram'a](#telegram-bildirimleri) da gönderilir.

| | Sarı | Kırmızı |
|---|---|---|
| Site | Son kontrol başarısız | Art arda iki kontrol başarısız |
| İşlemci, bellek (5 dk ortalaması), disk | %85 | %95 |
| SSL sertifikası | 14 günden az | 3 günden az |

## Deneme

Go 1.24 veya üstü gerekir.

```sh
cp config.example.json config.json   # siteleri ve parolayı düzenleyin
go run .
```

Ardından <http://127.0.0.1:8090> adresini açın. Parola boşsa her açılışta geçici bir parola üretilir ve günlüğe yazılır.

## Ayarlar

| Alan | Varsayılan | Açıklama |
|---|---|---|
| `listen` | `127.0.0.1:8090` | Dinlenecek adres |
| `password` | boş | Yönetici parolası, en az 8 karakter. `MONITOR_PASSWORD` ortam değişkeni bunun yerine geçer |
| `interval_seconds` | `30` | Site kontrol aralığı, en az 5 |
| `timeout_seconds` | `10` | Yanıt için beklenecek süre |
| `disks` | `["/"]` | İzlenecek bağlama noktaları |
| `log_file` | `events.jsonl` | Olay kaydı dosyası. systemd ile `/var/lib/monitor/events.jsonl` olur. `""` yazarsanız kayıt yalnızca bellekte tutulur |
| `telegram` | boş | `bot_token` ve `chat_id`, aşağıya bakın |
| `sites` | boş | `name`, `url` ve isteğe bağlı `expect` (beklenen HTTP kodu). `expect` yoksa 200-399 başarılı sayılır |

Ayar değişikliği için servisi yeniden başlatın.

## Telegram bildirimleri

1. Telegram'da [@BotFather](https://t.me/BotFather) ile konuşup `/newbot` yazın. Size `123456:ABC...` biçiminde bir anahtar verir.
2. Oluşturduğunuz bota herhangi bir mesaj gönderin. Bot, siz yazmadan size mesaj atamaz. Grup kullanacaksanız botu gruba ekleyip grupta `/start` yazın.
3. Tarayıcıda `https://api.telegram.org/bot<ANAHTAR>/getUpdates` adresini açın ve `"chat":{"id":...}` içindeki sayıyı alın. Grup numaraları eksiyle başlar.
4. `config.json` dosyasına yazıp servisi yeniden başlatın:

```json
"telegram": { "bot_token": "123456:ABC...", "chat_id": "987654321" }
```

Kurulum doğruysa hemen "Monitor başladı" mesajı gelir. Gelmezse nedeni sayfadaki Kayıtlar bölümünde yazar.

Site çöktüğünde ve düzeldiğinde, disk, bellek veya işlemci eşiği aşıldığında ve SSL süresi azaldığında mesaj gönderilir. Durum değişmedikçe mesaj tekrarlanmaz. Telegram'a ulaşılamazsa gönderim bir saate kadar yeniden denenir.

Bot anahtarını ele geçiren herkes botunuzu kullanabilir. `config.json` bu yüzden Git'e eklenmez; anahtarı başka bir dosyaya yazıp repoya göndermeyin.

## Sunucuya kurulum

```sh
CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o monitor .
sudo install -m 755 monitor /usr/local/bin/
sudo install -d /etc/monitor
sudo install -m 600 config.json /etc/monitor/config.json
sudo install -m 644 deploy/monitor.service /etc/systemd/system/
sudo systemctl daemon-reload
sudo systemctl enable --now monitor
journalctl -u monitor
```

Servis dışarıya kapalı dinler. Kendi sitenizin altında HTTPS ile açmak için nginx'e ekleyin:

```nginx
location /yonetim/ {
    proxy_pass http://127.0.0.1:8090/;
    proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
    proxy_set_header X-Forwarded-Proto $scheme;
}
```

Sayfa `https://siteniz.com/yonetim/` adresinde açılır. İki başlık da gereklidir: ilki hatalı giriş sınırını ziyaretçi başına uygular, ikincisi oturum çerezini yalnızca HTTPS ile gönderir.

## Sınırlar

- Grafikler ve kesinti listesi bellekte tutulur ve 24 saatle sınırlıdır; servis yeniden başlayınca sıfırlanır. Kayıtlar korunur.
- Servis izlediği sunucuda çalışıyorsa sunucu tamamen kapandığında haber veremez, Telegram mesajı da gönderemez.

## Geliştirme

```sh
go vet ./... && go test -race ./...
```

Yazı tipi: Instrument Sans, [SIL Open Font License](web/fonts/OFL.txt).
