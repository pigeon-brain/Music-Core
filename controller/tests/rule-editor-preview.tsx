// Isolated UI fixture. The production entry does not include this file.
import React, {useState} from 'react';
import {createRoot} from 'react-dom/client';
import RuleEditor from '../src/RuleEditor';
import {ruleError} from '../src/ruleValidation';
import {rulePredicate} from '../src/api/localRules';
import type {Rule, Track} from '../src/types';
import '../src/style.css';

const title = (value: string): Rule => ({kind: 'condition', field: 'title', op: 'contains', value});
const single = (): Rule => ({kind: 'not', children: [title('off vocal')]});
const multiple = (): Rule => ({kind: 'not', children: [{kind: 'any', children: [title('off vocal'), title('instrumental')]}]});
const nested = (): Rule => ({kind: 'not', children: [{kind: 'all', children: [title('off vocal'), title('instrumental')]}]});
const doubleNot = (): Rule => ({kind: 'not', children: [single()]});
const titles = ['Song', 'Song (off vocal)', 'Song (instrumental)', 'Song (off vocal instrumental)', 'Song (karaoke)', 'Song (acoustic)'];

function Fixture() {
  const [rule, setRule] = useState(single);
  const error = ruleError(rule);
  const matches = error ? [] : titles.filter(value => rulePredicate(rule)({metadata: {title: value}} as Track));
  return <main style={{padding: 16, maxWidth: 800}}>
    <div className="row">
      <button onClick={() => setRule(single())}>단일 제외 불러오기</button>
      <button onClick={() => setRule(multiple())}>복수 제외 불러오기</button>
      <button onClick={() => setRule(nested())}>중첩 제외 불러오기</button>
      <button onClick={() => setRule(doubleNot())}>이중 제외 불러오기</button>
      <button onClick={() => setRule(JSON.parse(JSON.stringify(rule)))}>저장 후 다시 열기</button>
    </div>
    <RuleEditor rule={rule} onChange={setRule}/>
    <pre data-testid="rule">{JSON.stringify(rule)}</pre>
    <output data-testid="validation">{error || '유효'}</output>
    <output data-testid="matches">{JSON.stringify(matches)}</output>
  </main>;
}
createRoot(document.getElementById('root')!).render(<Fixture/>);
