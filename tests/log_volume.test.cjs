// Запуск без сборки и зависимостей: node --test tests/log_volume.test.cjs
const test = require('node:test');
const assert = require('node:assert/strict');
const {readFileSync} = require('node:fs');
const {join} = require('node:path');

const page = readFileSync(join(__dirname, '../web/index.html'), 'utf8');
const source = page.slice(page.indexOf('const GOST_LOG_VOLUMES'), page.indexOf('const FORM_ROWS'));
const {table, logVolume} = Function(source + '\nreturn {table: GOST_LOG_VOLUMES, logVolume}')();

test('Все 105 значений ГОСТ возвращаются без пересчёта', () => {
  let count = 0;
  for (const [length, row] of Object.entries(table)) {
    row.forEach((volume, i) => {
      assert.deepEqual(logVolume(Number(length), 120 + 20 * i), {volume, exact: true});
      count++;
    });
  }
  assert.equal(count, 105);
  for (const [length, diameter] of [[4200, 200], [4000, 191], [7500, 600], [2000, 110]]) {
    assert.equal(logVolume(length, diameter).exact, false);
  }
});

test('Сбег в середине ячейки равен среднему по её четырём углам', () => {
  function taper(length, diameter) {
    const m = length / 1000;
    const middle = 2000 * Math.sqrt(logVolume(length, diameter).volume / (Math.PI * m));
    return 2 * (middle - diameter) / m;
  }
  const mean = (taper(4000, 200) + taper(4500, 200) + taper(4000, 220) + taper(4500, 220)) / 4;
  assert.ok(Math.abs(taper(4250, 210) - mean) < 1e-10);
});

test('Объём растёт по длине и диаметру, включая переходы через края таблицы', () => {
  const previous = new Float64Array(601);
  for (let l = 2500; l <= 7000; l += 5) {
    let left = 0;
    for (let d = 100; d <= 600; d++) {
      const {volume} = logVolume(l, d);
      if (!(volume > left && volume > previous[d])) assert.fail(`Нарушена монотонность на ${l} × Ø${d}`);
      previous[d] = left = volume;
    }
  }
});
