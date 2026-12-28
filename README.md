# Monit-r

Sitelerinizin HTTP durumunu ve sunucunun işlemci, bellek ve disk kullanımını parolalı bir yönetici sayfasında gösteren küçük bir servis. Tek bir Go dosyası olarak derlenir; veritabanı, Node veya başka bir bağımlılık istemez. Linux'ta çalışır.

## Neler gösterir

- **Durum:** Sayfanın üstündeki bant tek cümleyle sonucu söyler. Yeşil her şeyin yolunda olduğunu, sarı bir uyarı bulunduğunu, kırmızı ise hemen bakılması gerektiğini gösterir.
- **Siteler:** HTTP kodu, yanıt süresi ve geçmişi, erişim yüzdesi, SSL sertifikasının kalan günü.
- **Sunucu:** İşlemci ve bellek grafikleri, disk doluluğu, yük ortalaması.
- **Kesintiler:** Son 24 saatteki kesintilerin başlangıcı, süresi ve nedeni.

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
| `password` | boş | Yönetici parolası, en az 8 karakter. `MONITR_PASSWORD` ortam değişkeni bunun yerine geçer |
| `interval_seconds` | `30` | Site kontrol aralığı, en az 5 |
| `timeout_seconds` | `10` | Yanıt için beklenecek süre |
| `disks` | `["/"]` | İzlenecek bağlama noktaları |
| `sites` | boş | `name`, `url` ve isteğe bağlı `expect` (beklenen HTTP kodu). `expect` yoksa 200-399 başarılı sayılır |

Ayar değişikliği için servisi yeniden başlatın.

## Sunucuya kurulum

```sh
CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o monit-r .
sudo install -m 755 monit-r /usr/local/bin/
sudo install -d /etc/monit-r
sudo install -m 600 config.json /etc/monit-r/config.json
sudo install -m 644 deploy/monit-r.service /etc/systemd/system/
sudo systemctl daemon-reload
sudo systemctl enable --now monit-r
journalctl -u monit-r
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

- Geçmiş bellekte tutulur ve 24 saatle sınırlıdır; servis yeniden başlayınca sıfırlanır.
- Servis izlediği sunucuda çalışıyorsa sunucu tamamen kapandığında haber veremez.
- E-posta veya Telegram bildirimi göndermez.

## Geliştirme

```sh
go vet ./... && go test -race ./...
```

Yazı tipi: Instrument Sans, [SIL Open Font License](web/fonts/OFL.txt).
