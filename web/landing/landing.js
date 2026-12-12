// vaultdrive landing page: theme, language (English and Arabic), menu, sign-in link and the demo request.
// The page is fully readable without this script; it only adds the toggles and the email.
(() => {
  'use strict';

  const ar = {
    'skip': 'انتقل إلى المحتوى',
    'nav.security': 'الأمان',
    'nav.admin': 'الإدارة',
    'nav.workspace': 'مساحة العمل',
    'nav.deploy': 'النشر',
    'nav.faq': 'الأسئلة الشائعة',
    'nav.contact': 'تواصل معنا',
    'theme': 'التبديل بين الوضع الفاتح والداكن',
    'menu': 'القائمة',
    'signin': 'تسجيل الدخول',
    'cta.demo': 'اطلب عرضًا توضيحيًا',
    'cta.deploy': 'اعرف كيف يُنشر',
    'hero.badge': 'وصول مبكر للمؤسسات',
    'hero.title': 'منصة الملفات المشفّرة التي تديرها مؤسستك بنفسها',
    'hero.lead': 'ملفات ومستندات وجداول بيانات وتقاويم لشركتك كلها، مشفّرة من طرف إلى طرف وعلى خوادم تتحكم بها. مزوّد الهوية لديك يتولى تسجيل الدخول، وسياساتك تحدد من يرى ماذا، والخادم لا يخزّن إلا بيانات مشفّرة.',
    'hero.p1': 'معرفة صفرية: لا أحد على الخادم يستطيع قراءة ملفاتك',
    'hero.p2': 'دخول موحّد وتزويد SCIM عبر مزوّد الهوية الخاص بك',
    'hero.p3': 'كل مؤسسة معزولة عن غيرها افتراضيًا',
    'mock.sub': 'سياسة المؤسسة',
    'mock.live': 'مُطبّقة',
    'mock.sso': 'إلزام الدخول الموحّد',
    'mock.scim': 'التزويد عبر SCIM',
    'mock.ext': 'المشاركة الخارجية',
    'mock.extv': 'المؤسسات المرتبطة',
    'mock.wm': 'علامة مائية عند العرض',
    'mock.links': 'الروابط العامة تتطلب رمزًا بالبريد',
    'mock.pool': 'مساحة التخزين المشتركة',
    'mock.audit': 'سجل التدقيق',
    'mock.a1': 'أضاف مزوّد الهوية مستخدمًا',
    'mock.a2': 'رُفضت مشاركة خارج المؤسسة',
    'mock.a3': 'عُرض ملف مع علامة مائية',
    'mock.stored': 'ما يخزّنه الخادم',
    'strip.lead': 'مبني على معايير مفتوحة وعلى تطبيقات Proton Drive مفتوحة المصدر',
    'strip.s3': 'تخزين متوافق مع S3',
    'sec.eyebrow': 'الأمان وسيادة البيانات',
    'sec.title': 'مفاتيحك، وخوادمك، وضمن نطاقك القانوني',
    'sec.lead': 'يتم التشفير على جهاز كل شخص قبل رفع أي شيء. ومن يشغّل الخادم، سواء فريق تقنية المعلومات لديك أو شريك استضافة، لا يملك إلا بيانات مشفّرة، ولا يمكنه تسليم ما لا يستطيع قراءته.',
    'sec.c1t': 'تشفير من طرف إلى طرف',
    'sec.c1': 'محتوى الملفات وأسماؤها والمفاتيح وعبارات المرور والخصائص كلها تُشفَّر بمعيار OpenPGP في المتصفح أو التطبيق. ويستخدم تسجيل الدخول بروتوكول SRP، فلا يرى الخادم كلمة المرور أبدًا.',
    'sec.c2t': 'يعمل حيث تقرر',
    'sec.c2': 'في مركز بياناتك، أو سحابتك الخاصة، أو داخل بلدك. قاعدة البيانات والكتل المشفّرة على التخزين الذي تختاره: قرص محلي أو أي تخزين متوافق مع S3.',
    'sec.c3t': 'مؤسسات معزولة',
    'sec.c3': 'لا يستطيع أفراد مؤسسة العثور على أفراد مؤسسة أخرى أو دعوتهم ما لم يرتبط الطرفان. ويُضاف من هم من خارجها كضيوف للعرض فقط، بلا مساحة تخزين ولا مشاركة.',
    'sec.c4t': 'حسابات محصّنة',
    'sec.c4': 'تحقق بخطوتين عبر تطبيق أو مفتاح أمان، ويمكن للمسؤولين إلزامه، مع عبارة استرداد، وقفل الحساب بعد محاولات دخول فاشلة متكررة، وجلسات تنتهي صلاحيتها. وكل متصفح جديد لمستخدم الدخول الموحّد يُعتمد قبل أن يفتح مفاتيحه.',
    'flow.1t': 'يُشفَّر على الجهاز',
    'flow.1': 'يضع زميل عقدًا في مجلد مشترك، فيشفّره متصفحه بمفاتيح لا يملكها إلا أفراد مؤسستك.',
    'flow.2t': 'يُخزَّن مشفّرًا',
    'flow.2': 'يحتفظ خادمك بكتل مشفّرة وأسماء مشفّرة. فمن يسرق القرص أو يتطفل من المسؤولين لا يرى إلا رموزًا بلا معنى.',
    'flow.3t': 'يفكّ تشفيره الأشخاص المعنيون',
    'flow.3': 'لا يفتحه إلا من شُورك معهم، وتبقى سياسات العلامة المائية والتدقيق مرافقة للملف.',
    'adm.eyebrow': 'للمسؤولين',
    'adm.title': 'تحكم كامل دون الوصول إلى المحتوى',
    'adm.lead': 'يضع المسؤولون قواعد المؤسسة كلها: من يسجّل الدخول، ومن يشارك مع من، وما الذي يُسجَّل. ويفعلون ذلك كله دون أن يتمكنوا من قراءة ملف أحد.',
    'adm.f1t': 'الدخول الموحّد',
    'adm.f1': 'سجّل دخول الموظفين عبر مزوّد الهوية لديك بمعيار OpenID Connect، وألزم به كل من على نطاقك. ويبقى للمالك طريق للدخول إن تعطّل المزوّد.',
    'adm.f2t': 'التزويد عبر SCIM',
    'adm.f2': 'دع Okta أو Microsoft Entra ID أو أي دليل يدعم SCIM 2.0 يضيف الأشخاص ويوقفهم. وإيقاف شخص ينهي جلساته فورًا.',
    'adm.f3t': 'سياسة المشاركة',
    'adm.f3': 'اسمح بالمشاركة مع الضيوف والمؤسسات المرتبطة، أو مع المؤسسات المرتبطة فقط، أو امنعها عن كل من هو خارج المؤسسة. وكل محاولة مرفوضة تُسجَّل.',
    'adm.f4t': 'العلامات المائية وتقارير العرض',
    'adm.f4': 'اطبع اسم المشاهد ووقت العرض وعنوانه على الملفات والمستندات والتنزيلات، وسجّل كل عرض وتنزيل وطباعة.',
    'adm.f5t': 'سجل التدقيق',
    'adm.f5': 'اطّلع في مكان واحد على عمليات الدخول وتغييرات العضوية والأدوار والتزويد وتغييرات السياسات والمشاركات المرفوضة في مؤسستك، وصدّرها.',
    'adm.f6t': 'التحكم بالروابط العامة',
    'adm.f6': 'اقصر الرابط على عناوين بريد محددة يجب أن يُدخل أصحابها رمزًا يُرسل إليهم، وأضف للروابط كلمة مرور وتاريخ انتهاء.',
    'adm.f7t': 'المساحات المشتركة',
    'adm.f7': 'مساحات للفرق تملكها المؤسسة لا من أنشأها، ولكل منها حصة تخزين خاصة.',
    'adm.f8t': 'نطاقك الخاص',
    'adm.f8': 'قدّم التطبيقات على نطاق شركتك، مثل drive.yourcompany.com، مع إصدار الشهادات تلقائيًا.',
    'adm.f9t': 'المقاعد ومساحة التخزين',
    'adm.f9': 'وزّع مساحة المؤسسة على الأعضاء، وادعُ الأشخاص أو أزلهم، وأدر الأدوار من لوحة واحدة.',
    'ws.eyebrow': 'مساحة عمل واحدة مشفّرة',
    'ws.title': 'كل ما تعمل عليه فرقك في مكان واحد',
    'ws.lead': 'يحصل الموظفون على تطبيقات مألوفة على الويب، ويظهر زملاؤهم جهات اتصال وفرقًا. ولا يخرج شيء مما ينشئونه عن التشفير.',
    'ws.c1t': 'الملفات والصور',
    'ws.c1': 'مجلدات، وسجل الإصدارات، وسلة المحذوفات، والملفات الأخيرة والمفضلة، وألبومات الصور، مع المشاركة مع الأشخاص والفرق.',
    'ws.c2t': 'مستندات بالتعاون اللحظي',
    'ws.c2': 'اكتبوا معًا مع مؤشرات مباشرة وتعليقات، بتشفير من طرف إلى طرف.',
    'ws.c3t': 'ملفات Word وExcel وPowerPoint',
    'ws.c3': 'افتح ملفات .docx و.xlsx و.pptx وحرّرها مع زملائك في محرر مكتبي يعمل كليًا داخل المتصفح، فلا يرى الخادم الملف.',
    'ws.c4t': 'التقويم',
    'ws.c4': 'تقاويم ومواعيد مشفّرة تتزامن بين التطبيقات.',
    'ws.c5t': 'النشاط',
    'ws.c5': 'موجز لما تغيّر في المجلدات التي تشاركها، مع ملخصات بالبريد.',
    'ws.c6t': 'الانتقال من Nextcloud',
    'ws.c6': 'ينقل الموظفون ملفاتهم ومشاركاتهم عند أول دخول، وكل شيء يُشفَّر في متصفحهم أثناء النقل.',
    'ws.lang': 'واجهات بالعربية والإنجليزية، مع دعم كامل للكتابة من اليمين إلى اليسار.',
    'dep.eyebrow': 'النشر',
    'dep.title': 'انشره على بنية تحتية تثق بها',
    'dep.lead': 'يتكوّن vaultdrive من برنامج خادم واحد ومجموعة تطبيقات ويب. يبدأ على خادم Linux واحد ويكبر مع مؤسستك.',
    'tag.ready': 'متاح',
    'tag.soon': 'قريبًا',
    'dep.c1t': 'مركز بياناتك',
    'dep.c1': 'شغّله على أجهزتك باستخدام Docker Compose. يصدر Caddy شهادات TLS، وتُحدَّث بنية قاعدة البيانات تلقائيًا بعد أخذ نسخة احتياطية، والنسخ الاحتياطي بأمر واحد.',
    'dep.c2t': 'سحابتك الخاصة',
    'dep.c2': 'أي خادم Linux افتراضي في المنطقة التي تختارها، مع PostgreSQL وتخزين متوافق مع S3، وPrometheus وGrafana للمراقبة والتنبيهات.',
    'dep.c3t': 'مثبّت للشبكات المعزولة وداخل المنشأة',
    'dep.c3': 'مثبّت موجَّه للشبكات غير المتصلة بالإنترنت، مع إصدارات موقّعة يمكنك التحقق منها قبل التثبيت.',
    'st.eyebrow': 'أين نحن الآن',
    'st.title': 'وضوح فيما هو جاهز وما هو قادم',
    'st.lead': 'vaultdrive في مرحلة الوصول المبكر. هذا ما يمكن للمؤسسات استخدامه اليوم وما نبنيه الآن.',
    'st.r1': 'الملفات والمستندات والملفات المكتبية والصور والتقويم على الويب، مشفّرة من طرف إلى طرف',
    'st.r2': 'المؤسسات والعزل والضيوف والمؤسسات المرتبطة',
    'st.r3': 'الدخول الموحّد عبر OpenID Connect، والتزويد عبر SCIM 2.0',
    'st.r4': 'سياسة المشاركة، ورموز البريد للروابط العامة، والعلامات المائية، وسجل التدقيق',
    'st.r5': 'النطاقات الخاصة، والمساحات المشتركة، ومساحة التخزين المشتركة',
    'st.r6': 'الاستضافة الذاتية عبر Docker Compose، والنسخ الاحتياطي والمراقبة',
    'st.s1': 'سجل تدقيق مقاوم للتلاعب مع التصدير',
    'st.s2': 'مفاتيح تشفير مقاومة للحوسبة الكمومية لكل حساب جديد',
    'st.s3': 'مثبّت للشبكات المعزولة وإصدارات موقّعة',
    'st.s4': 'تراخيص المقاعد للمؤسسات',
    'st.s5': 'حزمة وثائق الامتثال',
    'st.s6': 'تحقق كامل من تطبيقات سطح المكتب والجوال',
    'faq.eyebrow': 'أسئلة',
    'faq.title': 'ما تسألنا عنه فرق الأمن',
    'faq.q1': 'هل يستطيع من يشغّل الخادم قراءة ملفاتنا؟',
    'faq.a1': 'لا. الملفات وأسماؤها والمفاتيح التي تفتحها تُشفَّر على أجهزة موظفيك، وكلمات المرور لا تصل إلى الخادم أبدًا. يستطيع المسؤول إدارة الحسابات والتخزين والسياسات، لكنه لا يملك أي مفتاح يفتح المحتوى.',
    'faq.q2': 'هل يمكننا استخدام مزوّد الهوية الحالي لدينا؟',
    'faq.a2': 'نعم. يعمل أي مزوّد يدعم OpenID Connect، ونختبره مع Keycloak. ومع SCIM 2.0 يحدد دليلك من يملك حسابًا، وحذف شخص منه يوقفه هنا فورًا.',
    'faq.q3': 'كيف يعمل الدخول الموحّد مع التشفير من طرف إلى طرف؟',
    'faq.a3': 'لا يملك مستخدم الدخول الموحّد كلمة مرور تفتح مفاتيحه، لذا يحتفظ كل متصفح له بسرّ خاص بالجهاز. ويُعتمد المتصفح الجديد من متصفح يستخدمه مسبقًا، أو من المسؤول، أو بكلمة مرور احتياطية. ولا يرى الخادم ذلك السرّ أبدًا.',
    'faq.q4': 'ما الذي يمنع وصول بياناتنا إلى مؤسسة أخرى؟',
    'faq.a4': 'المؤسسات معزولة افتراضيًا. لا يستطيع من هم خارج مؤسستك البحث عن موظفيك أو دعوتهم مباشرة، وأنت من يقرر إن كان يحق لأحد من الخارج استلام مشاركات أصلًا.',
    'faq.q5': 'هل vaultdrive حاصل على شهادات؟',
    'faq.a5': 'ليس بعد. نعدّ وثائق الامتثال، وسنوضح بدقة ما تغطيه حين تجهز. ولأنك تستضيفه بنفسك، تبقى البيانات في الموقع وتحت الضوابط التي تعتمدها أصلًا.',
    'faq.q6': 'هل vaultdrive جزء من Proton؟',
    'faq.a6': 'لا. vaultdrive خادم مستقل يتوافق مع واجهة برمجة تطبيقات Proton Drive مفتوحة المصدر، ولا يرتبط بشركة Proton AG ولا تعتمده.',
    'demo.title': 'شاهد vaultdrive بسياساتكم أنتم',
    'demo.lead': 'أخبرنا عن مؤسستك، وسنعرض لفريقك لوحة الإدارة والدخول الموحّد والنشر على بنيتكم التحتية.',
    'demo.p1': 'جولة تعريفية لفرق تقنية المعلومات والأمن لديكم',
    'demo.p2': 'مؤسسة تجريبية لتجربتها مع مزوّد الهوية لديكم',
    'demo.p3': 'خطة نشر تناسب شبكتكم',
    'f.name': 'الاسم الكامل',
    'f.email': 'بريد العمل',
    'f.org': 'المؤسسة',
    'f.size': 'عدد الأشخاص',
    'f.size1': 'من 1 إلى 50',
    'f.size2': 'من 51 إلى 250',
    'f.size3': 'من 251 إلى 1,000',
    'f.size4': 'أكثر من 1,000',
    'f.deploy': 'أين ستشغّله؟',
    'f.d1': 'مركز بياناتنا',
    'f.d2': 'سحابتنا الخاصة',
    'f.d3': 'شبكة غير متصلة بالإنترنت',
    'f.d4': 'لم نقرر بعد',
    'f.msg': 'ما الذي ينبغي أن نعرفه؟',
    'f.note': 'سيفتح هذا رسالة بريد إلى فريقنا ببياناتك. لن يُرسل شيء حتى تضغط إرسال.',
    'f.missing': 'أكمل الاسم وبريد العمل والمؤسسة.',
    'f.nocontact': 'لم يحدد مشغّل هذا الموقع عنوانًا للتواصل بعد.',
    'foot.disclaimer': 'vaultdrive مشروع مستقل، ولا يرتبط بشركة Proton AG ولا تعتمده.',
  };
  const en = {
    'f.missing': 'Fill in your name, work email and organization.',
    'f.nocontact': 'The people who run this site have not set a contact address yet.',
  };

  const root = document.documentElement;
  const store = {
    get: (k) => { try { return localStorage.getItem(k); } catch { return null; } },
    set: (k, v) => { try { localStorage.setItem(k, v); } catch { /* private mode */ } },
  };

  // Theme: the visitor's choice, else the system's.
  const dark = window.matchMedia('(prefers-color-scheme: dark)');
  const applyTheme = (t) => { root.dataset.theme = t; };
  applyTheme(store.get('vd-theme') || (dark.matches ? 'dark' : 'light'));
  dark.addEventListener?.('change', (e) => { if (!store.get('vd-theme')) applyTheme(e.matches ? 'dark' : 'light'); });
  document.getElementById('theme-toggle').addEventListener('click', () => {
    const next = root.dataset.theme === 'dark' ? 'light' : 'dark';
    applyTheme(next);
    store.set('vd-theme', next);
  });

  // Language. The English text is the page itself; Arabic comes from the table above.
  const original = new Map();
  for (const el of document.querySelectorAll('[data-i18n]')) original.set(el, el.textContent);
  for (const el of document.querySelectorAll('[data-i18n-aria]')) original.set(el, el.getAttribute('aria-label'));
  const englishTitle = document.title;
  let lang = 'en';
  const t = (key) => (lang === 'ar' ? ar[key] : en[key]) || key;
  const applyLang = (l) => {
    lang = l;
    root.lang = l;
    root.dir = l === 'ar' ? 'rtl' : 'ltr';
    for (const el of document.querySelectorAll('[data-i18n]')) {
      el.textContent = l === 'ar' && ar[el.dataset.i18n] ? ar[el.dataset.i18n] : original.get(el);
    }
    for (const el of document.querySelectorAll('[data-i18n-aria]')) {
      el.setAttribute('aria-label', l === 'ar' && ar[el.dataset.i18nAria] ? ar[el.dataset.i18nAria] : original.get(el));
    }
    document.title = l === 'ar' ? 'vaultdrive: منصة الملفات المشفّرة التي تديرها مؤسستك بنفسها' : englishTitle;
    const btn = document.getElementById('lang-toggle');
    btn.textContent = l === 'ar' ? 'EN' : 'ع';
    btn.lang = l === 'ar' ? 'en' : 'ar';
    btn.setAttribute('aria-label', l === 'ar' ? 'English' : 'العربية');
  };
  const saved = store.get('vd-lang');
  const wanted = new URLSearchParams(location.search).get('lang');
  const initial = wanted === 'ar' || wanted === 'en' ? wanted
    : saved || ((navigator.language || '').toLowerCase().startsWith('ar') ? 'ar' : 'en');
  if (initial === 'ar') applyLang('ar');
  document.getElementById('lang-toggle').addEventListener('click', () => {
    const next = lang === 'ar' ? 'en' : 'ar';
    applyLang(next);
    store.set('vd-lang', next);
  });

  // Menu on narrow screens.
  const menu = document.getElementById('menu-toggle');
  const links = document.getElementById('nav-links');
  menu.addEventListener('click', () => {
    const open = links.classList.toggle('open');
    menu.setAttribute('aria-expanded', String(open));
  });
  links.addEventListener('click', (e) => {
    if (e.target.closest('a')) { links.classList.remove('open'); menu.setAttribute('aria-expanded', 'false'); }
  });

  // Sign in goes to the Account app of the domain Caddy serves the apps on (VAULTDRIVE_APPS_DOMAIN).
  const appsDomain = (document.querySelector('meta[name="vd-apps-domain"]')?.content || '').trim().toLowerCase();
  const signin = document.getElementById('signin');
  if (/^[a-z0-9-]+(\.[a-z0-9-]+)+$/.test(appsDomain)) {
    signin.href = `https://account.${appsDomain}/drive`;
  } else {
    signin.hidden = true;
  }

  // The demo request becomes an email the visitor sends themselves; the page has no form backend.
  const meta = document.querySelector('meta[name="vd-contact"]');
  const contact = (meta?.content || '').trim();
  const hasContact = /^[^\s@<>"'{}]+@[^\s@<>"'{}]+\.[^\s@<>"'{}]+$/.test(contact);
  const form = document.getElementById('demo-form');
  const note = document.getElementById('form-note');
  form.addEventListener('submit', (e) => {
    e.preventDefault();
    const data = new FormData(form);
    let missing = false;
    for (const name of ['name', 'email', 'org']) {
      const input = form.elements[name];
      const bad = !String(data.get(name) || '').trim() || (name === 'email' && !input.checkValidity());
      input.setAttribute('aria-invalid', String(bad));
      missing ||= bad;
    }
    if (missing) {
      note.textContent = t('f.missing');
      note.classList.add('error');
      return;
    }
    if (!hasContact) {
      note.textContent = t('f.nocontact');
      note.classList.add('error');
      return;
    }
    note.classList.remove('error');
    note.textContent = lang === 'ar' ? ar['f.note'] : original.get(note);
    const sizeLabel = form.elements.size.selectedOptions[0].textContent;
    const deployLabel = form.elements.deploy.selectedOptions[0].textContent;
    const subject = `vaultdrive demo request: ${data.get('org')}`;
    const body = [
      `Name: ${data.get('name')}`,
      `Work email: ${data.get('email')}`,
      `Organization: ${data.get('org')}`,
      `Number of people: ${sizeLabel}`,
      `Deployment: ${deployLabel}`,
      '',
      String(data.get('message') || ''),
    ].join('\n');
    location.href = `mailto:${contact}?subject=${encodeURIComponent(subject)}&body=${encodeURIComponent(body)}`;
  });
})();
