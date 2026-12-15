const test = require('node:test');
const assert = require('node:assert/strict');
const {readFileSync} = require('node:fs');
const {join} = require('node:path');

const page = readFileSync(join(__dirname, '../web/index.html'), 'utf8');
const section = (start, end) => page.slice(page.indexOf(start), page.indexOf(end, page.indexOf(start)));
const calculate = Function('D', 'boardLabel', 'hasInvalidPDFText', 'FW_NAMES',
  section('const osum =', 'const payTxt =') +
  section('const positiveInt =', 'const rounded =') +
  section('function takeBoardLitres(', 'const orderSummary =') +
  'return {orderDraft, cents, oDue};');

const board = {id: 5, count: 2, volume_m3: 0.017};
const row = {type: 'board', board: 5, cnt: 1, price: 12345};
const draft = {delivery: 0.01, extra: 0.02, rows: [row, row, {type: 'firewood', kind: 'split', vol: 0.009, price: 12345}]};
function editor(b = board) {
  return calculate({boards: [b], con: {}, fw: {split_m3: 1}}, () => 'Доска', () => false, {split: 'Колотые'});
}

test('Заказ совпадает с TestOrderAccounting в PostgreSQL, повторный расчёт не меняет склад', () => {
  const {orderDraft, oDue} = editor();
  for (let i = 0; i < 2; i++) {
    const result = orderDraft(draft);
    assert.equal(result.error, '');
    assert.equal(result.volume, 0.026);
    assert.equal(result.total, 321.01);
    assert.equal(oDue({total_price: result.total, paid_amount: 321}), 0.01);
  }
});

test('При разных ценах вторая строка получает 8 литров из 17', () => {
  const {orderDraft} = editor();
  const result = orderDraft({...draft, rows: [row, {...row, price: 1000}]});
  assert.equal(result.total, 119.14);
  assert.equal(result.volume, 0.017);
});

test('Нельзя оставить штуки без объёма или внести доли копейки', () => {
  const {orderDraft, cents} = editor({...board, volume_m3: 0.001});
  assert.ok(orderDraft({...draft, rows: [row]}).error);
  assert.ok(orderDraft({...draft, rows: [{...row, cnt: 2, price: 1.005}]}).error);
  assert.ok(Number.isNaN(cents('0,001')));
  assert.equal(cents('111,11'), 11111);
});
