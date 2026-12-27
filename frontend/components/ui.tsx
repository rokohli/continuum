export function Button({className,variant="default",...props}: React.ComponentProps<"button"> & {variant?: "default" | "outline" | "ghost" | "danger"}) {
  return <button className={["button", "button-"+variant, className].filter(Boolean).join(" ")} {...props} />;
}
export function Input({className,...props}:React.ComponentProps<"input">) {
  return <input className={["input", className].filter(Boolean).join(" ")} {...props} />;
}
export function Textarea(props:React.ComponentProps<"textarea">) {
  return <textarea className="input textarea" {...props} />;
}
