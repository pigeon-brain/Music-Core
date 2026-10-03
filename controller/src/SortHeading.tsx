import {ArrowDown,ArrowUp,ArrowUpDown} from 'lucide-react';
export default function SortHeading({field,label,sort,descending,change,className}:{field:string;label:string;sort:string;descending:boolean;change:(field:string,descending:boolean)=>void;className?:string}){
 const active=sort===field;
 return <th className={className} aria-sort={active?(descending?'descending':'ascending'):'none'}><button className="sort-heading" onClick={()=>change(field,active?!descending:false)}>{label}{active?descending?<ArrowDown/>:<ArrowUp/>:<ArrowUpDown className="idle-sort"/>}</button></th>;
}
