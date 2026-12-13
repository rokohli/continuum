"use client";

import { useId, useState, type ReactNode } from "react";
import { Button } from "./ui";

type Choice = readonly [value: string, label: string];

export function Choices({label, options, name, value, defaultValue, disabled, onChange, list=false}:{
  label:string; options:readonly Choice[]; name?:string; value?:string; defaultValue?:string;
  disabled?:boolean; onChange?:(value:string)=>void; list?:boolean;
}) {
  const id=useId();
  const initial=options.some(([key])=>key===defaultValue)?defaultValue:options[0]?.[0];
  return <fieldset className="choice-field" disabled={disabled}>
    <legend>{label}</legend>
    <div className={list?"choice-options choice-list":"choice-options"}>
      {options.map(([key,text])=><label className="choice-option" key={key}>
        <input type="radio" name={name??id} value={key}
          checked={value===undefined?undefined:value===key} defaultChecked={value===undefined?initial===key:undefined}
          onChange={event=>{if(event.target.checked)onChange?.(key);}}/>
        <span>{text}</span>
      </label>)}
    </div>
  </fieldset>;
}

export function Disclosure({label,children,defaultOpen=false,onOpenChange}:{
  label:string; children:ReactNode; defaultOpen?:boolean; onOpenChange?:(open:boolean)=>void;
}) {
  const id=useId();
  const [open,setOpen]=useState(defaultOpen);
  return <div className="text-disclosure">
    <Button type="button" variant="ghost" aria-expanded={open} aria-controls={id} onClick={()=>{
      setOpen(!open);
      onOpenChange?.(!open);
    }}><span>{label}</span><small aria-hidden="true">{open?"Hide":"Show"}</small></Button>
    <div id={id} className="disclosure-body stack" hidden={!open}>{children}</div>
  </div>;
}
