const test = require('node:test');
const assert = require('node:assert/strict');
const {readFileSync} = require('node:fs');
const {join} = require('node:path');

const page = readFileSync(join(__dirname, '../web/index.html'), 'utf8');
const section = (start, end) => page.slice(page.indexOf(start), page.indexOf(end, page.indexOf(start)));
const calculate = Function('D', 'boardLabel', 'hasInvalidPDFText', 'FW_NAMES',
  section('const isUnedged =', 'const boardTitle =') +
  section('const boardGroupKey =', 'const logGroupKey =') +
  section('const osum =', 'const payTxt =') +
  section('const positiveInt =', 'const rounded =') +
  section('function takeBoardLitres(', 'const orderSummary =') +
  section('function mergeCart(', 'function readCart(') +
  'return {orderDraft, cents, oDue, boardGroupKey, groupBoards, mergeCart};');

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

const edged = {board_type:'edged', species:'Ель', grade:'1', height_mm:25, width_mm:100, length_mm:3400};
const unedged = {...edged, board_type:'unedged', width_mm:0};
function catalogDraft(batches, items) {
  const {orderDraft, boardGroupKey, groupBoards, mergeCart} = editor();
  const rows = items.map(([spec,cnt,price]) => ({type:'board', spec, board:boardGroupKey(spec), cnt, price}));
  return orderDraft({rows:mergeCart(rows), groups:groupBoards(batches), delivery:0, extra:0});
}

test('Обрезная доска из 102 партий совпадает с TestCatalogPieceSawingFIFO', () => {
  const batches = Array.from({length:101}, (_,id) => ({...edged,id:id+1,count:1,volume_m3:.009}));
  batches.unshift({...edged,id:102,count:9,volume_m3:.077});
  const d = catalogDraft(batches, [[edged,101,1000.09], [edged,3,1000.09]]);
  assert.equal(d.error, '');
  assert.equal(d.lines.size, 1);
  assert.equal(d.count, 104);
  assert.equal(d.volume, .884);
  assert.equal(d.total, 884.08);
  assert.equal(d.stock[0].used, 935);
  assert.equal(batches[0].count, 9);
});

test('Необрезная списывается по id вне зависимости от порядка загрузки и цены', () => {
  const batches = [{...unedged,id:3,count:6,volume_m3:.21}, {...unedged,id:1,grade:'2',count:50,volume_m3:2},
    {...unedged,id:2,count:2,volume_m3:.051}];
  const d = catalogDraft(batches, [[unedged,1,1000], [unedged,3,2000]]);
  assert.equal(d.error, '');
  assert.deepEqual([...d.lines.values()].map(l => l.litres), [26,95]);
  assert.equal(d.total, 216);
  assert.equal(d.volume, .121);
});

test('Нехватка считается суммарно по сортам с учётом уже добавленных строк', () => {
  const second = {...edged,grade:'2'};
  const batches = [{...edged,id:1,count:4,volume_m3:.034}, {...second,id:2,count:6,volume_m3:.051}];
  const d = catalogDraft(batches, [[edged,3,1000], [second,7,1500], [edged,3,2000]]);
  assert.ok(d.error);
  assert.deepEqual(d.stock.map(s => [s.amount-s.available,s.missingLitres]), [[2,17],[1,9]]);
  assert.equal(catalogDraft([], [[unedged,3,1000]]).stock[0].missingLitres, null);
});

test('Нельзя провести две отдельные партии по пол-литра с нулевой долей во второй', () => {
  const small = {...edged,height_mm:10,width_mm:50,length_mm:1000};
  const batches = [1,2].map(id => ({...small,id,count:1,volume_m3:.001}));
  assert.ok(catalogDraft(batches, [[small,2,1000]]).invalid);
});
