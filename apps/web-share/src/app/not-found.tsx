import { StatePanel } from "@/components/StatePanel";

export default function NotFound() {
  return <StatePanel title="Nothing on this frequency" body="This link doesn't point to anything we can show. It may have been mistyped or removed." path="/" />;
}
