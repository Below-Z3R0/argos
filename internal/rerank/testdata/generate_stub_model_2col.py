#!/usr/bin/env python3
"""Genera testdata/stub_reranker_2col.onnx: el mismo stub, pero con dos
columnas de logit por par.

Sirve para comprobar que el modulo valida la forma del tensor de salida.
Un cross-encoder de una sola columna (el caso real) emite [batch, 1]; uno
con cabeza de dos clases emite [batch, 2]. El modulo debe leer la columna
correcta en los dos casos.

Uso:  python3 generate_stub_model_2col.py
Salida: stub_reranker_2col.onnx (en el mismo directorio)
"""

from pathlib import Path

import numpy as np
import onnx
from onnx import TensorProto, helper, numpy_helper


def main() -> None:
    input_ids = helper.make_tensor_value_info(
        "input_ids", TensorProto.INT64, ["batch", "seq"]
    )
    attention_mask = helper.make_tensor_value_info(
        "attention_mask", TensorProto.INT64, ["batch", "seq"]
    )
    logits = helper.make_tensor_value_info("logits", TensorProto.FLOAT, ["batch", 2])

    nodes = [
        helper.make_node("Mul", ["input_ids", "attention_mask"], ["masked_ids"]),
        helper.make_node("Cast", ["masked_ids"], ["masked_f32"], to=TensorProto.FLOAT),
        helper.make_node("ReduceSum", ["masked_f32", "axes"], ["row_sum"], keepdims=1),
        # Duplica la fila: [batch, 1] -> [batch, 2].
        helper.make_node("Concat", ["row_sum", "row_sum"], ["logits"], axis=1),
    ]

    inits = [numpy_helper.from_array(np.array([1], dtype=np.int64), "axes")]

    graph = helper.make_graph(
        nodes,
        "stub_reranker_2col",
        [input_ids, attention_mask],
        [logits],
        initializer=inits,
    )
    model = helper.make_model(
        graph,
        producer_name="argos-testdata",
        opset_imports=[helper.make_opsetid("", 13)],
    )
    model.ir_version = 8
    onnx.checker.check_model(model)

    out = Path(__file__).parent / "stub_reranker_2col.onnx"
    onnx.save(model, out)
    print(f"wrote {out} ({out.stat().st_size} bytes)")


if __name__ == "__main__":
    main()
