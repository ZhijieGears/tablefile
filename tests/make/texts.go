package main

// texts are small tables in the languages each legacy charset is used for: a header and rows of names, places,
// products and remarks, as exported spreadsheets hold them. They are written here; the charset of each case is the
// one its bytes were encoded in, so the expected charset is known by construction.
type text struct {
	lang    string
	charset string // the label golang.org/x/text encodes with
	expect  string // the name detection should give: the charset, or one that decodes these bytes the same
	rows    [][]string
}

var texts = []text{
	{"en/fr/de/es", "windows-1252", "windows-1252", [][]string{
		{"Name", "Stadt", "Produkt", "Bemerkung"},
		{"François Dupré", "Besançon", "Crème brûlée", "Livré à l'entrepôt numéro 3"},
		{"Jürgen Müller", "München", "Käsespätzle", "Größe passt, Lieferung pünktlich"},
		{"José Muñoz", "Logroño", "Piña colada", "Pagó con tarjeta; envío mañana"},
		{"Søren Ærø", "Århus", "Smørrebrød", "Leveret før tiden"},
		{"Zoë Brontë", "Reykjavík", "Café au lait", "Réservé pour l'été"},
	}},
	{"pl/cs", "windows-1250", "windows-1250", [][]string{
		{"Nazwisko", "Miasto", "Towar", "Uwagi"},
		{"Łukasz Wójcik", "Łódź", "Żółte jabłka", "Dostawa w środę, płatność gotówką"},
		{"Małgorzata Kowalczyk", "Kraków", "Świeże śledzie", "Zamówienie potwierdzone przez księgową"},
		{"Jiří Novák", "Plzeň", "Pšeničná mouka", "Účet zaplacen, zboží převezme řidič"},
		{"Zdeněk Dvořák", "České Budějovice", "Žluté švestky", "Dodání příští čtvrtek"},
	}},
	{"pl", "iso-8859-2", "ISO-8859-2", [][]string{
		{"Nazwisko", "Miasto", "Uwagi"},
		{"Łukasz Wójcik", "Łódź", "Dostawa w środę, płatność gotówką"},
		{"Agnieszka Ślęzak", "Gdańsk", "Ściągnięto należność za październik"},
		{"Bożena Jaśkiewicz", "Świnoujście", "Źle zaksięgowana faktura, prośba o korektę"},
	}},
	{"ru", "windows-1251", "windows-1251", [][]string{
		{"Фамилия", "Город", "Товар", "Примечание"},
		{"Иванов Сергей", "Москва", "Чай чёрный", "Доставка в пятницу после обеда"},
		{"Петрова Анна", "Санкт-Петербург", "Молоко", "Оплата наличными при получении"},
		{"Сидоров Николай", "Новосибирск", "Хлеб ржаной", "Заказ подтверждён менеджером"},
		{"Кузнецова Ольга", "Екатеринбург", "Сыр твёрдый", "Счёт выставлен, ждём оплату"},
	}},
	{"ru", "koi8-r", "KOI8-U", [][]string{
		{"Фамилия", "Город", "Примечание"},
		{"Иванов Сергей", "Москва", "Доставка в пятницу после обеда"},
		{"Петрова Анна", "Санкт-Петербург", "Оплата наличными при получении"},
		{"Сидоров Николай", "Новосибирск", "Заказ подтверждён менеджером"},
	}},
	{"uk", "koi8-u", "KOI8-U", [][]string{
		{"Прізвище", "Місто", "Примітка"},
		{"Шевченко Тарас", "Київ", "Доставка в п'ятницю після обіду"},
		{"Ковальчук Ірина", "Львів", "Оплата готівкою під час отримання"},
		{"Бондаренко Євген", "Харків", "Замовлення підтверджене менеджером"},
	}},
	{"ru", "ibm866", "IBM866", [][]string{
		{"Фамилия", "Город", "Примечание"},
		{"Иванов Сергей", "Москва", "Доставка в пятницу после обеда"},
		{"Петрова Анна", "Санкт-Петербург", "Оплата наличными при получении"},
		{"Сидоров Николай", "Новосибирск", "Заказ подтверждён менеджером"},
	}},
	{"el", "windows-1253", "windows-1253", [][]string{
		{"Επώνυμο", "Πόλη", "Σημείωση"},
		{"Παπαδόπουλος Γιώργος", "Αθήνα", "Παράδοση την Παρασκευή το απόγευμα"},
		{"Νικολάου Μαρία", "Θεσσαλονίκη", "Πληρωμή με μετρητά κατά την παραλαβή"},
		{"Γεωργίου Δημήτρης", "Πάτρα", "Η παραγγελία επιβεβαιώθηκε από τον υπεύθυνο"},
	}},
	{"tr", "windows-1254", "windows-1254", [][]string{
		{"Soyadı", "Şehir", "Açıklama"},
		{"Yılmaz Ayşe", "İstanbul", "Teslimat cuma öğleden sonra yapılacak"},
		{"Öztürk Mehmet", "İzmir", "Ödeme teslimatta nakit olarak alınacak"},
		{"Çelik Gülşen", "Eskişehir", "Sipariş müdür tarafından onaylandı"},
	}},
	{"he", "windows-1255", "windows-1255", [][]string{
		{"שם משפחה", "עיר", "הערה"},
		{"כהן דוד", "ירושלים", "משלוח ביום שישי אחרי הצהריים"},
		{"לוי שרה", "תל אביב", "תשלום במזומן בעת קבלת המשלוח"},
		{"מזרחי יוסף", "חיפה", "ההזמנה אושרה על ידי המנהל"},
	}},
	{"ar", "windows-1256", "windows-1256", [][]string{
		{"اسم العائلة", "المدينة", "ملاحظة"},
		{"الأحمد محمد", "القاهرة", "التوصيل يوم الجمعة بعد الظهر"},
		{"الحسن فاطمة", "الرياض", "الدفع نقدا عند الاستلام"},
		{"العلي أحمد", "دبي", "تم تأكيد الطلب من قبل المدير"},
	}},
	{"lt/lv", "windows-1257", "windows-1257", [][]string{
		{"Pavardė", "Miestas", "Pastaba"},
		{"Kazlauskas Jonas", "Vilnius", "Pristatymas penktadienį po pietų"},
		{"Bērziņa Līga", "Rīga", "Apmaksa skaidrā naudā saņemot preci"},
		{"Žukauskienė Rūta", "Kaunas", "Užsakymą patvirtino vadovas"},
	}},
	{"vi", "windows-1258", "windows-1258", [][]string{
		{"Họ tên", "Thành phố", "Ghi chú"},
		{"Nguyễn Văn An", "Hà Nội", "Giao hàng vào chiều thứ sáu"},
		{"Trần Thị Bình", "Đà Nẵng", "Thanh toán bằng tiền mặt khi nhận hàng"},
		{"Lê Hoàng Cường", "Hải Phòng", "Đơn hàng đã được quản lý xác nhận"},
	}},
	{"th", "windows-874", "windows-874", [][]string{
		{"นามสกุล", "เมือง", "หมายเหตุ"},
		{"สมชาย ใจดี", "กรุงเทพมหานคร", "จัดส่งวันศุกร์ช่วงบ่าย"},
		{"สมหญิง รักไทย", "เชียงใหม่", "ชำระเงินสดเมื่อได้รับสินค้า"},
		{"ประเสริฐ มั่นคง", "ภูเก็ต", "ผู้จัดการยืนยันคำสั่งซื้อแล้ว"},
	}},
	{"zh-Hans", "gbk", "GBK", [][]string{
		{"姓名", "城市", "产品", "备注"},
		{"张伟", "北京", "绿茶", "周五下午送货，请提前联系"},
		{"王芳", "上海", "牛奶", "货到付款，需要开具发票"},
		{"李娜", "广州", "大米", "订单已经由经理确认"},
		{"刘洋", "深圳", "苹果", "客户要求明天上午到达"},
	}},
	{"zh-Hans", "gb18030", "gb18030", [][]string{
		{"姓名", "城市", "备注"},
		{"张伟", "北京", "周五下午送货，请提前联系"},
		{"王芳", "上海", "货到付款，需要开具发票"},
		{"李娜", "成都", "生僻字𠀀已经录入系统"},
	}},
	{"zh-Hant", "big5", "Big5", [][]string{
		{"姓名", "城市", "產品", "備註"},
		{"陳志明", "台北", "綠茶", "週五下午送貨，請提前聯絡"},
		{"林美玲", "高雄", "牛奶", "貨到付款，需要開立發票"},
		{"黃建國", "台中", "白米", "訂單已經由經理確認"},
		{"張家豪", "香港", "蘋果", "客戶要求明天上午送達"},
	}},
	{"ja", "shift_jis", "Shift_JIS", [][]string{
		{"氏名", "都市", "商品", "備考"},
		{"佐藤太郎", "東京", "緑茶", "金曜日の午後に配送してください"},
		{"鈴木花子", "大阪", "牛乳", "代金引換で支払います"},
		{"高橋健一", "名古屋", "ソース", "注文は担当者が確認しました"},
		{"田中美咲", "福岡", "表示ラベル", "明日の午前中に届けてほしい"},
	}},
	{"ja", "euc-jp", "EUC-JP", [][]string{
		{"氏名", "都市", "備考"},
		{"佐藤太郎", "東京", "金曜日の午後に配送してください"},
		{"鈴木花子", "大阪", "代金引換で支払います"},
		{"高橋健一", "名古屋", "注文は担当者が確認しました"},
	}},
	{"ko", "euc-kr", "EUC-KR", [][]string{
		{"이름", "도시", "상품", "비고"},
		{"김민준", "서울", "녹차", "금요일 오후에 배송해 주세요"},
		{"이서연", "부산", "우유", "물건을 받을 때 현금으로 결제합니다"},
		{"박지훈", "대구", "쌀", "주문은 담당자가 확인했습니다"},
		{"최유진", "인천", "사과", "내일 오전까지 도착하기를 원합니다"},
	}},
}
