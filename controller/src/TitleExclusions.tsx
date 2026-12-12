import {useState} from 'react';
import {Plus,X} from 'lucide-react';
import type {Rule} from './types';
import {splitTitleExclusions,uniqueTitleTerms,vocalVersionTerms,withTitleExclusions} from './titleExclusionRules';
import './mixPage.css';

export default function TitleExclusions({rule,onChange,disabled=false}:{rule?:Rule|null;onChange:(rule:Rule|null)=>void;disabled?:boolean}) {
  const [draft,setDraft]=useState(''),[error,setError]=useState(''),{terms}=splitTitleExclusions(rule);
  const presetApplied=uniqueTitleTerms([...terms,...vocalVersionTerms]).length===uniqueTitleTerms(terms).length;
  function add(additions:string[],clearDraft=false){
    const next=uniqueTitleTerms([...terms,...additions]);
    if(next.length>30){setError('제외 단어는 최대 30개까지 추가할 수 있습니다.');return;}
    onChange(withTitleExclusions(rule,next));
    if(clearDraft)setDraft('');
    setError('');
  }
  const addDraft=()=>add(draft.split(','),true);
  return <section className="title-exclusions" aria-label="곡 제목 제외">
    <button type="button" disabled={disabled||presetApplied} onClick={()=>add(vocalVersionTerms)}>
      <Plus size={16}/>{presetApplied?'보컬 없는 버전 제외 적용됨':'보컬 없는 버전 제외'}
    </button>
    <label>제목에 이 단어가 포함된 곡 제외
      <span className="exclusion-input"><input aria-label="제외할 제목 단어" placeholder="예: off vocal, instrumental" maxLength={500} disabled={disabled||terms.length>=30}
        value={draft} onChange={e=>setDraft(e.target.value)} onKeyDown={e=>{if(e.key==='Enter'&&!e.nativeEvent.isComposing){e.preventDefault();if(draft.trim())addDraft();}}}/>
        <button type="button" disabled={disabled||!draft.trim()||terms.length>=30} onClick={addDraft}><Plus size={16}/>추가</button></span>
    </label>
    <p className="small muted">쉼표로 여러 단어를 추가할 수 있습니다. 하나라도 포함되면 제외합니다.</p>
    {error&&<p role="alert" className="error small">{error}</p>}
    <div className="exclusion-terms">{terms.map((term,i)=><button type="button" key={i} disabled={disabled} aria-label={`${term} 제외 취소`} onClick={()=>onChange(withTitleExclusions(rule,terms.filter((_,n)=>n!==i)))}>{term}<X size={14}/></button>)}</div>
  </section>;
}
