const { chromium } = require('playwright'), fs = require('fs');
(async () => {
  const b = await chromium.launch(), u = f => 'file://' + __dirname + '/' + f;
  if (process.argv[2] === 'bilder') {
    const foto = async (h, w, hh, out) => {
      const p = await b.newPage({ viewport: { width: w, height: hh }, deviceScaleFactor: 1.5 });
      await p.goto(u(h)); await p.evaluate(() => document.fonts.ready);
      await p.screenshot({ path: __dirname + '/bilder/' + out, type: 'jpeg', quality: 85 });
    };
    await foto('titel.html', 1050, 1485, 'titel.jpg');
    await foto('kopf.html', 1050, 52, 'kopf.jpg');
  } else {
    const p = await b.newPage();
    await p.goto(u('anleitung.html'));
    const kopf = fs.readFileSync(__dirname + '/bilder/kopf.jpg').toString('base64');
    await p.pdf({ path: __dirname + '/../setup/Medusa-Anleitung.pdf', preferCSSPageSize: true, printBackground: true, outline: true, tagged: true, displayHeaderFooter: true,
      headerTemplate: `<div style="width:100%;margin:-5mm 0 0;padding:0;-webkit-print-color-adjust:exact"><img style="width:210mm;display:block" src="data:image/jpeg;base64,${kopf}"></div>`,
      footerTemplate: '<div style="width:100%;text-align:center;font:8pt sans-serif;color:#5b6c63">Bedienungsanleitung · Seite <span class="pageNumber"></span></div>' });
  }
  await b.close();
})();
