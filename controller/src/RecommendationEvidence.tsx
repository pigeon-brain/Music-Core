export default function RecommendationEvidence({method,similarity,reason}:{method:string;similarity:number|null;reason:string}){
  const label=method==='sonic'?'음향 분석':method==='metadata'?'아티스트·장르 기반 · 음향 분석 대체':method==='playlist'?'재생목록에서 선택':method==='library'?'라이브러리에서 선택':'추천 근거 미확인';
  const score=method==='sonic'&&typeof similarity==='number'&&Number.isFinite(similarity)&&similarity>=0&&similarity<=1
    ?` · 음향 유사도 ${(similarity*100).toFixed(1)}%`:'';
  return <small>{label}{score}{reason?` · ${reason}`:''}</small>;
}
