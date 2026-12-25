// FSS landing page: language (English and Arabic), menu, the Sign in and Help links, and the demo request.
// The page is fully readable without this script. Light and dark follow the system (landing.css).
(() => {
  'use strict';

  const ar = {
    'skip': 'انتقل إلى المحتوى',
    'nav.label': 'أقسام الصفحة',
    'nav.security': 'الأمان',
    'nav.admin': 'الإدارة',
    'nav.workspace': 'مساحة العمل',
    'nav.deploy': 'النشر',
    'nav.faq': 'الأسئلة',
    'nav.help': 'المساعدة',
    'nav.contact': 'تواصل معنا',
    'menu': 'القائمة',
    'signin': 'تسجيل الدخول',
    'cta.demo': 'اطلب عرضًا توضيحيًا',

    'hero.eyebrow': 'للشركات والجهات الحكومية',
    'hero.title': 'ملفات مؤسستك مشفّرة على كل جهاز، وعلى خوادم تديرها أنت',
    'hero.lead': 'Drive والمستندات وجداول البيانات والتقويم للمؤسسة كلها. تُشفَّر الملفات وأسماؤها على جهاز كل شخص قبل رفعها، ولا يستطيع الخادم فتحها: فهو لا يرى أبدًا كلمة مرور ولا مفتاحًا غير مقفل.',
    'hero.note': 'لديك حساب؟ سجّل الدخول ببريد العمل أو بالدخول الموحّد لمؤسستك.',
    'facts.label': 'باختصار',
    'fact.1t': 'التشفير على الجهاز',
    'fact.1': 'قبل أن يغادر أي شيء المتصفح أو التطبيق.',
    'fact.2t': 'لا كلمات مرور على الخادم',
    'fact.2': 'يعتمد الدخول على بروتوكول SRP، فلا تُرسل كلمة المرور أبدًا.',
    'fact.3t': 'على بنية تحتية تختارها',
    'fact.3': 'في مركز بياناتك أو سحابتك الخاصة، داخل بلدك.',
    'fact.4t': 'كل وصول مسجَّل',
    'fact.4': 'سجل تدقيق موقَّع يكشف أي تلاعب، ويمكنك تصديره.',
    'shot.alt': 'FSS Drive: صفحة ملفاتي وفيها أربعة ملفات، وشارة الخادم في الشريط العلوي',
    'shot.cap': 'FSS Drive في المتصفح. تُظهر الشارة في الشريط العلوي اسم الخادم الذي تتصل به.',

    'sec.eyebrow': 'الأمان',
    'sec.title': 'ما يراه الخادم وما لا يراه',
    'sec.lead': 'يجري التشفير على جهاز كل شخص. يحتفظ الخادم بما يحتاجه لتشغيل الخدمة، ولا شيء يمكّنه من قراءة عملكم. وهذا هو الحدّ بدقة.',
    'sec.encT': 'مشفّر من طرف إلى طرف على الجهاز',
    'enc.1': 'محتوى الملفات، وأسماء الملفات والمجلدات',
    'enc.2': 'المستندات وتعليقاتها، وملفات Word وExcel وPowerPoint',
    'enc.3': 'الصور ومصغّراتها',
    'enc.4': 'عناوين مواعيد التقويم وأماكنها وأوصافها',
    'enc.5': 'المفاتيح الخاصة: لا يحفظها الخادم إلا مقفلة',
    'enc.6': 'كلمات المرور: يعتمد الدخول على SRP، فلا تُرسل كلمة المرور أبدًا',
    'sec.visT': 'ظاهر للخادم ليتمكن من تشغيل الخدمة',
    'vis.1': 'أحجام الملفات وأوقاتها وبنية المجلدات',
    'vis.2': 'من يشارك مع من، وعناوين البريد الإلكتروني',
    'vis.3': 'أوقات مواعيد التقويم وتكرارها والمدعوون إليها',
    'vis.4': 'سجل التدقيق: من فعل ماذا، ومتى، ومن أي عنوان شبكة',
    'who.title': 'من يستطيع فتح الملف',
    'who.1t': 'من شورك معهم الملف',
    'who.1': 'يفتحونه في متصفحهم أو تطبيقهم، بمفاتيحهم الخاصة.',
    'who.2t': 'مسؤولو مؤسستك، لحسابات تديرها المؤسسة فقط',
    'who.2': 'يستطيع المسؤول الدخول إلى حساب تديره المؤسسة، لمساعدة شخص فقد الوصول إلى حسابه مثلًا. وهي خطوة مستقلة تُسجَّل في سجل التدقيق، ويُبلَّغ بها العضو بالبريد. أما الأعضاء الذين يحتفظون بمفاتيحهم خاصة فلا سبيل إلى ملفاتهم.',
    'who.3t': 'من يشغّل الخادم',
    'who.3': 'لا يملك أي مفتاح يفتح الملفات. والقرص المسروق أو النسخة الاحتياطية لا يُظهران إلا كتلًا وأسماء مشفّرة.',
    'flow.label': 'رحلة الملف',
    'flow.1t': 'التشفير على الجهاز',
    'flow.1': 'يضع زميل عقدًا في مجلد مشترك، فيشفّر متصفحه الملف واسمه قبل رفع أي شيء.',
    'flow.2t': 'التخزين مشفّرًا',
    'flow.2': 'يحتفظ خادمكم بكتل مشفّرة واسم مشفّر، مع الحجم والأوقات التي يحتاجها لمزامنة الجميع.',
    'flow.3t': 'يفتحه الأشخاص المعنيون',
    'flow.3': 'يفكّ من شورك معهم تشفيره على أجهزتهم. وتُسجَّل المعاينات والتنزيلات في التطبيقات، وتحمل علامة مائية إن طلبت سياستكم ذلك.',

    'adm.eyebrow': 'الإدارة',
    'adm.title': 'تحكّم كامل، والوصول إلى المحتوى حيث تسمح به فقط',
    'adm.lead': 'يحدد المسؤولون من يستطيع الدخول، ومن يشارك مع من، وما الذي يُسجَّل. ويبقى المحتوى مشفّرًا من طرف إلى طرف: فالسبيل الوحيد لأن يفتح المسؤول ملفات شخص ما هو الدخول المسجَّل الموضح أعلاه، ولحسابات تديرها المؤسسة فقط.',
    'adm.f1t': 'الدخول الموحّد',
    'adm.f1': 'سجّل دخول الموظفين عبر مزوّد الهوية لديكم بمعيار OpenID Connect، واجعله إلزاميًا لكل من في نطاقكم. ويحتفظ المالك بطريق للدخول إن تعطّل المزوّد.',
    'adm.f2t': 'التزويد عبر SCIM',
    'adm.f2': 'دع Okta أو Microsoft Entra ID أو أي دليل يدعم SCIM 2.0 يضيف الأشخاص ويعطّلهم. وتعطيل شخص ينهي جلساته فورًا.',
    'adm.f3t': 'اعتماد المتصفحات الجديدة',
    'adm.f3': 'يجب اعتماد أي متصفح جديد لمستخدم الدخول الموحّد قبل أن يفتح مفاتيحه: من متصفح يستخدمه مسبقًا، أو من المسؤول، أو بكلمة مرور احتياطية.',
    'adm.f4t': 'سياسة المشاركة',
    'adm.f4': 'اسمح بالمشاركة مع الضيوف والمؤسسات المرتبطة، أو مع المؤسسات المرتبطة فقط، أو امنعها عن كل من هو خارج المؤسسة. وتُسجَّل كل محاولة مرفوضة.',
    'adm.f5t': 'ضوابط الروابط العامة',
    'adm.f5': 'اقصر الرابط على عناوين بريد محددة يُدخل أصحابها رمزًا يُرسل إليهم، وامنح الروابط كلمة مرور وتاريخ انتهاء.',
    'adm.f6t': 'التحقق بخطوتين',
    'adm.f6': 'تطبيقات المصادقة ومفاتيح الأمان، ويستطيع المسؤولون جعلها إلزامية. وتُرفض محاولات الدخول الفاشلة المتكررة لفترة.',
    'adm.f7t': 'سجل تدقيق يكشف التلاعب',
    'adm.f7': 'عمليات الدخول، وتغييرات العضوية والأدوار، والتزويد، وتغييرات السياسات، والمشاركات المرفوضة، في سلسلة تجزئة يوقّعها الخادم. صدّره، ويستطيع المدقق التحقق من أنه لم يُغيَّر فيه شيء ولم يُحذف.',
    'adm.f8t': 'العلامات المائية وسجل المعاينة',
    'adm.f8': 'اطبع اسم المشاهد والوقت والعنوان على المعاينات والطباعة وتنزيلات الصور وملفات PDF، وسجّل كل معاينة وتنزيل وطباعة تُبلغ عنها التطبيقات. العلامات المائية تردع التسريب وتتتبّعه، لكنها لا تمنع لقطة الشاشة.',
    'adm.f9t': 'الأقراص المشتركة',
    'adm.f9': 'أقراص للفرق تملكها المؤسسة لا من أنشأها، ولكل منها مساحة تخزين خاصة.',
    'adm.f10t': 'نطاقكم الخاص',
    'adm.f10': 'قدّم التطبيقات على نطاق مؤسستكم، مثل drive.example.gov.sa، مع إصدار الشهادات تلقائيًا.',
    'adm.f11t': 'المقاعد والتخزين',
    'adm.f11': 'وزّع مساحة المؤسسة على الأعضاء، وادعُ الأشخاص أو أزلهم، وأدر الأدوار من لوحة واحدة.',
    'adm.f12t': 'المزيد لفرق الأمن',
    'adm.f12': 'عبر واجهة برمجة الإدارة: الحجز القانوني، والشبكات المسموح بها، وحدود مدة الجلسات، وتقارير الاستخدام والمشاركة.',

    'ws.eyebrow': 'مساحة العمل',
    'ws.title': 'كل ما تعمل عليه فرقكم في مكان واحد',
    'ws.lead': 'يحصل الموظفون على تطبيقات مألوفة على الويب بالعربية أو الإنجليزية، ويظهر زملاؤهم جهات اتصال وفرقًا. وكل ما يكتبونه يبقى مشفّرًا من طرف إلى طرف.',
    'ws.c1t': 'Drive والصور',
    'ws.c1': 'مجلدات وسجل للإصدارات وسلة مهملات، والملفات الأخيرة والمميّزة، وألبومات للصور، مع المشاركة مع الأشخاص والفرق.',
    'ws.c2t': 'مستندات في الوقت الفعلي',
    'ws.c2': 'اكتبوا معًا بمؤشرات حيّة وتعليقات، مشفّرة من طرف إلى طرف.',
    'ws.c3t': 'ملفات Word وExcel وPowerPoint',
    'ws.c3': 'افتح ملفات .docx و.xlsx و.pptx وحرّرها مع زملائك في محرر مكتبي يعمل في المتصفح. وتنتقل التعديلات بين المحررين مشفّرة.',
    'ws.c4t': 'التقويم',
    'ws.c4': 'تقاويم تُشفَّر عناوين مواعيدها وأماكنها وأوصافها من طرف إلى طرف، تشاركها مع زملائك.',
    'ws.c5t': 'النشاط',
    'ws.c5': 'موجز بما تغيّر في المجلدات التي تشاركها، مع ملخصات بالبريد.',
    'ws.c6t': 'العربية والإنجليزية',
    'ws.c6': 'كل التطبيقات باللغتين، مع واجهة كاملة من اليمين إلى اليسار بالعربية.',
    'phone.alt': 'FSS Drive على الجوال',

    'dep.eyebrow': 'النشر',
    'dep.title': 'انشره على بنية تحتية تثق بها',
    'dep.lead': 'FSS برنامج خادم واحد ومجموعة من تطبيقات الويب. يعمل على جهاز Linux واحد في البداية، ويكبر مع مؤسستك.',
    'dep.c1t': 'مركز بياناتكم',
    'dep.c1': 'شغّله على أجهزتكم باستخدام Docker Compose. يصدر Caddy شهادات TLS، وتُحدَّث قاعدة البيانات تلقائيًا بعد أخذ نسخة احتياطية، والنسخ الاحتياطي أمر واحد.',
    'dep.c2t': 'سحابتكم الخاصة',
    'dep.c2': 'أي جهاز Linux افتراضي في المنطقة التي تختارها، مع PostgreSQL وتخزين متوافق مع S3، وPrometheus وGrafana للمراقبة والتنبيهات.',
    'dep.c3t': 'إصدارات موقّعة',
    'dep.c3': 'صور الخادم والويب موقّعة بأداة cosign، ومعها إثبات مصدر البناء وقائمة مكوّنات البرمجيات، فتتحقق مما تشغّله قبل تثبيته.',
    'dep.c4t': 'مفاتيح مقاومة للحوسبة الكمّية',
    'dep.c4': 'تستخدم المفاتيح الجديدة خوارزميات مقاومة للحوسبة الكمّية، ML-KEM وML-DSA، تقترن كل منها بخوارزمية تقليدية. ويتوفر ملف اختياري يتبع مجموعة خوارزميات CNSA 2.0، وهو ليس شهادة اعتماد.',
    'st.title': 'ما هو جاهز وما هو قادم',
    'st.lead': 'FSS في مرحلة الوصول المبكر. هذا ما تستطيع المؤسسات استخدامه اليوم، وما نعمل عليه.',
    'tag.ready': 'متاح اليوم',
    'tag.soon': 'قادم',
    'st.r1': 'Drive والمستندات والملفات المكتبية والصور والتقويم على الويب، مشفّرة من طرف إلى طرف',
    'st.r2': 'المؤسسات والعزل والضيوف والمؤسسات المرتبطة',
    'st.r3': 'الدخول الموحّد عبر OpenID Connect، والتزويد عبر SCIM 2.0',
    'st.r4': 'سياسة المشاركة، ورموز البريد للروابط العامة، والعلامات المائية',
    'st.r5': 'سجل تدقيق يكشف التلاعب، مع التصدير',
    'st.r6': 'مفاتيح مقاومة للحوسبة الكمّية للحسابات الجديدة',
    'st.r7': 'إصدارات موقّعة مع إثبات المصدر',
    'st.r8': 'النطاقات الخاصة والأقراص المشتركة ومساحات التخزين المشتركة',
    'st.r9': 'الاستضافة الذاتية عبر Docker Compose، مع النسخ الاحتياطي والمراقبة',
    'st.s1': 'حزمة وثائق الامتثال',
    'st.s2': 'التحقق الكامل من تطبيقات سطح المكتب والجوال مع FSS',

    'faq.eyebrow': 'الأسئلة',
    'faq.title': 'ما تسألنا عنه فرق الأمن',
    'faq.q1': 'هل يستطيع من يشغّل الخادم قراءة ملفاتنا؟',
    'faq.a1': 'لا. الملفات وأسماؤها والمفاتيح التي تفتحها تُشفَّر على أجهزة موظفيكم، وكلمات المرور لا تصل إلى الخادم أبدًا. لكن الخادم يرى ما يحتاجه لتشغيل الخدمة: الأحجام والأوقات وبنية المجلدات، ومن يشارك مع من، وأوقات مواعيد التقويم.',
    'faq.q2': 'هل يستطيع مسؤولونا فتح ملفات أحد الموظفين؟',
    'faq.a2': 'فقط لحسابات تديرها مؤسستكم، وبالدخول إلى ذلك الحساب تحديدًا، وهو ما يُسجَّل في سجل التدقيق ويُبلَّغ به العضو بالبريد. أما العضو الذي يحتفظ بمفاتيحه خاصة فيمكن إدارته أو إيقافه أو إزالته، لكن لا يستطيع المسؤول فتح ملفاته.',
    'faq.q3': 'تطبيقات الويب تأتي من الخادم، فهل لذلك أثر؟',
    'faq.a3': 'نعم، كما في كل خدمة مشفّرة تُستخدم في المتصفح: فالمتصفح يشغّل الشيفرة التي يرسلها الخادم. ولهذا يعمل FSS على خوادم تتحكمون بها، وتأتي الإصدارات موقّعة لتتحققوا منها قبل التثبيت.',
    'faq.q4': 'هل يمكننا استخدام مزوّد الهوية الحالي لدينا؟',
    'faq.a4': 'نعم. يعمل أي مزوّد يدعم OpenID Connect، ونختبره مع Keycloak. ومع SCIM 2.0 يحدد دليلكم من يملك حسابًا، وحذف شخص منه يوقفه هنا فورًا.',
    'faq.q5': 'كيف يعمل الدخول الموحّد مع التشفير من طرف إلى طرف؟',
    'faq.a5': 'لا يملك مستخدم الدخول الموحّد كلمة مرور تفتح مفاتيحه، لذا يحتفظ كل متصفح له بسرّ خاص بالجهاز. ويُعتمد المتصفح الجديد من متصفح يستخدمه مسبقًا، أو من المسؤول، أو بكلمة مرور احتياطية. ولا يرى الخادم ذلك السرّ أبدًا. واعتماد المسؤول يمنحه الوصول إلى مفاتيح العضو، لذا يُسجَّل ويُبلَّغ العضو بالبريد.',
    'faq.q6': 'ما الذي يمنع وصول بياناتنا إلى مؤسسة أخرى؟',
    'faq.a6': 'المؤسسات معزولة افتراضيًا. لا يستطيع من هم خارج مؤسستكم البحث عن موظفيكم أو دعوتهم مباشرة، وأنتم من يقرر إن كان يحق لأحد من الخارج استلام مشاركات أصلًا.',
    'faq.q7': 'هل FSS حاصل على شهادات؟',
    'faq.a7': 'ليس بعد. نعدّ وثائق الامتثال، وسنوضح بدقة ما تغطيه حين تجهز. ولأنكم تستضيفونه بأنفسكم، تبقى البيانات في الموقع وتحت الضوابط التي تعتمدونها أصلًا.',
    'faq.q8': 'هل FSS جزء من Proton؟',
    'faq.a8': 'لا. FSS خادم مستقل يعمل مع تطبيقات Proton Drive مفتوحة المصدر، ولا يرتبط بشركة Proton AG ولا تعتمده.',
    'faq.more': 'تجد أدلة خطوة بخطوة للموظفين والمسؤولين في صفحات المساعدة.',
    'faq.moreLink': 'افتح المساعدة',

    'demo.eyebrow': 'تواصل معنا',
    'demo.title': 'شاهد FSS بسياساتكم أنتم',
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
    'foot.label': 'روابط التذييل',
    'foot.disclaimer': 'FSS مشروع مستقل، ولا يرتبط بشركة Proton AG ولا تعتمده.',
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

  // The apps' domain (VAULTDRIVE_APPS_DOMAIN): Sign in goes to its Account app, Help to Drive's /help/.
  const appsDomain = (document.querySelector('meta[name="vd-apps-domain"]')?.content || '').trim().toLowerCase();
  const hasApps = /^[a-z0-9-]+(\.[a-z0-9-]+)+$/.test(appsDomain);
  for (const a of document.querySelectorAll('.js-signin')) {
    if (hasApps) a.href = `https://account.${appsDomain}/drive`;
    else a.hidden = true;
  }
  for (const el of document.querySelectorAll('.js-signin-note, .js-help, .js-help-wrap')) {
    if (!hasApps) el.hidden = true;
  }
  const setHelp = (l) => {
    if (!hasApps) return;
    for (const a of document.querySelectorAll('a.js-help')) {
      a.href = `https://drive.${appsDomain}/help/${l === 'ar' ? 'ar/' : ''}`;
    }
  };

  // Language. The English text is the page itself; Arabic comes from the table above.
  const original = new Map();
  const attrs = [['data-i18n-aria', 'aria-label'], ['data-i18n-alt', 'alt']];
  for (const el of document.querySelectorAll('[data-i18n]')) original.set(el, el.textContent);
  for (const [data, attr] of attrs) {
    for (const el of document.querySelectorAll(`[${data}]`)) el.setAttribute(`data-en-${attr}`, el.getAttribute(attr) || '');
  }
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
    for (const [data, attr] of attrs) {
      for (const el of document.querySelectorAll(`[${data}]`)) {
        const key = el.getAttribute(data);
        el.setAttribute(attr, l === 'ar' && ar[key] ? ar[key] : el.getAttribute(`data-en-${attr}`));
      }
    }
    document.title = l === 'ar' ? 'FSS: ملفات مؤسستك مشفّرة، على خوادم تديرها أنت' : englishTitle;
    const btn = document.getElementById('lang-toggle');
    btn.textContent = l === 'ar' ? 'English' : 'العربية';
    btn.lang = l === 'ar' ? 'en' : 'ar';
    setHelp(l);
  };
  const saved = store.get('vd-lang');
  const wanted = new URLSearchParams(location.search).get('lang');
  const initial = wanted === 'ar' || wanted === 'en' ? wanted
    : saved || ((navigator.language || '').toLowerCase().startsWith('ar') ? 'ar' : 'en');
  applyLang(initial === 'ar' ? 'ar' : 'en');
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
    const subject = `FSS demo request: ${data.get('org')}`;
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
