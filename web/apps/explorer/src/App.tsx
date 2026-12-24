import { Route, Routes } from "react-router";
import { AddressPage } from "./pages/Address";
import { AssetPage } from "./pages/Asset";
import { AssetsPage } from "./pages/Assets";
import { BlockPage } from "./pages/Block";
import { BlocksPage } from "./pages/Blocks";
import { HomePage } from "./pages/Home";
import { NodesPage } from "./pages/Nodes";
import { NotFoundPage } from "./pages/NotFound";
import { ParamsPage } from "./pages/Params";
import { TxPage } from "./pages/Tx";
import { TxsPage } from "./pages/Txs";
import { ValidatorsPage } from "./pages/Validators";
import { Shell } from "./shell";

export function App() {
  return (
    <Routes>
      <Route element={<Shell />}>
        <Route index element={<HomePage />} />
        <Route path="blocks" element={<BlocksPage />} />
        <Route path="block/:ref" element={<BlockPage />} />
        <Route path="txs" element={<TxsPage />} />
        <Route path="tx/:id" element={<TxPage />} />
        <Route path="assets" element={<AssetsPage />} />
        <Route path="asset/:id" element={<AssetPage />} />
        <Route path="address/:addr" element={<AddressPage />} />
        <Route path="validators" element={<ValidatorsPage />} />
        <Route path="nodes" element={<NodesPage />} />
        <Route path="params" element={<ParamsPage />} />
        <Route path="*" element={<NotFoundPage />} />
      </Route>
    </Routes>
  );
}
