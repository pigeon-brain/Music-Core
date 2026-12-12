import type {Rule} from './types';

export const vocalVersionTerms = ['off voice','off-voice','off vocal','off-vocal','instrumental'];

export function uniqueTitleTerms(terms:string[]):string[] {
  const seen=new Set<string>();
  return terms.map(term=>term.trim()).filter(term=>{
    const key=term.normalize('NFKC').toLowerCase();
    if(!key||seen.has(key))return false;
    seen.add(key);
    return true;
  });
}

function termsOf(rule:Rule):string[]|null {
  if(rule.kind!=='not'||rule.children?.length!==1)return null;
  const child=rule.children[0],rows=child.kind==='any'?child.children:child.kind==='condition'?[child]:null;
  if(!rows?.length||rows.some(r=>r.kind!=='condition'||r.field!=='title'||r.op!=='contains'||typeof r.value!=='string'))return null;
  return rows.map(r=>String(r.value));
}
export function splitTitleExclusions(rule?:Rule|null):{terms:string[];rest:Rule|null} {
  if(!rule)return {terms:[],rest:null};
  const terms=termsOf(rule);
  if(terms)return {terms,rest:null};
  if(rule.kind==='all') {
    const index=rule.children?.findIndex(r=>termsOf(r)!==null)??-1;
    if(index>=0){const children=rule.children!.filter((_,i)=>i!==index);return {terms:termsOf(rule.children![index])!,rest:children.length?{...rule,children}:null};}
  }
  return {terms:[],rest:rule};
}
export function withTitleExclusions(rule:Rule|null|undefined,terms:string[]):Rule|null {
  const {rest}=splitTitleExclusions(rule),unique=uniqueTitleTerms(terms);
  if(!unique.length)return rest;
  const excluded:Rule={kind:'not',children:[{kind:'any',children:unique.map(value=>({kind:'condition',field:'title',op:'contains',value}))}]};
  return rest?rest.kind==='all'?{...rest,children:[...(rest.children||[]),excluded]}:{kind:'all',children:[rest,excluded]}:excluded;
}
