import { clsx } from "clsx";
import { twMerge } from "tailwind-merge";

export function Button({className,variant="default",...props}: React.ComponentProps<"button"> & {variant?: "default" | "outline" | "ghost" | "danger"}) {
  return <button className={twMerge(clsx("button", "button-"+variant, className))} {...props} />;
}
export function Input({className,...props}:React.ComponentProps<"input">) {
  return <input className={twMerge(clsx("input",className))} {...props} />;
}
export function Textarea(props:React.ComponentProps<"textarea">) {
  return <textarea className="input textarea" {...props} />;
}
