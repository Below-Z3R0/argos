#!/usr/bin/env python3
"""Genera testdata/stub_reranker.onnx: un cross-encoder minimo y determinista.

El objetivo no es la correccion semantica sino ejercitar el camino real del
modulo (session ONNX, padding, mascara de atencion, sigmoid) sin depender
del modelo de 570 MB bge-reranker-v2-m3-int8 ni de red.

El logit de cada par es la suma de los ids de token presentes (masked), de
modo que dos pasajes distintos producen logits distintos y dos pasajes
identicos producen el mismo logit. Eso permite verificar empates y orden.

Uso:  python3 generate_stub_model.py
Salida: stub_reranker.onnx (en el mismo directorio)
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
    logits = helper.make_tensor_value_info("logits", TensorProto.FLOAT, ["batch", 1])

    nodes = [
        helper.make_node("Mul", ["input_ids", "attention_mask"], ["masked_ids"]),
        helper.make_node("Cast", ["masked_ids"], ["masked_f32"], to=TensorProto.FLOAT),
        helper.make_node("ReduceSum", ["masked_f32", "axes"], ["logits"], keepdims=1),
    ]

    inits = [numpy_helper.from_array(np.array([1], dtype=np.int64), "axes")]

    graph = helper.make_graph(
        nodes,
        "stub_reranker",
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

    out = Path(__file__).parent / "stub_reranker.onnx"
    onnx.save(model, out)
    print(f"wrote {out} ({out.stat().st_size} bytes)")


if __name__ == "__main__":
    main()
