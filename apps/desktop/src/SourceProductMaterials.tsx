import Icon from "./Icon";

// An editable item keeps a heading for assistive technology without repeating
// the visible title field. Converted items show the source title once.
export function SourceProductHeading({title,converted}:{title:string;converted:boolean}) {
  return <h2 className={converted ? undefined : "una-visually-hidden"}>{title}</h2>;
}

export default function SourceProductLink({url,label}:{url:string;label:string}) {
  if (!/^https?:\/\//i.test(url)) return label;
  return <a href={url} title={url} target="_blank" rel="noopener noreferrer" className="source-link">
    {label} <Icon name="external" size={14}/>
  </a>;
}
